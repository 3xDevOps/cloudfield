package sshd

import (
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// errClientsClosed refuses an in-process call while the server takes no
// clients because it is about to stop.
func errClientsClosed() *protocol.Error {
	return &protocol.Error{Code: protocol.CodeUnavailable, Message: "the server is stopping because nothing was using it; try again in a few seconds"}
}

// Use reports the client connections and in-process calls open now, the
// links of worker hosts aside, and when a member's connection or call
// last began or ended; zero when none has since the server started. A
// connection still in its handshake, or held while the server is closed
// to clients, is open and is no use yet.
func (s *Server) Use() (open int, last time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns) - s.hostLinks + s.localCalls + s.held + int(s.opening.Load()), s.lastUse
}

// CloseToClients closes the server to clients and reports true, when no
// connection or in-process call is open; with one open it changes nothing.
// While closed, a new connection waits and a new call is refused, and
// either is remembered. OpenToClients serves the connections that waited
// and takes calls again. KeepClosed keeps the server closed for good,
// dropping every later connection, and reports true, unless a connection
// or call came since CloseToClients: then it changes nothing.
func (s *Server) CloseToClients() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.quiet != nil || len(s.conns)-s.hostLinks+s.localCalls+int(s.opening.Load()) > 0 {
		return false
	}
	s.quiet, s.arrived = make(chan struct{}), false
	return true
}

func (s *Server) OpenToClients() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.quiet == nil || s.stopping || s.closed {
		return
	}
	close(s.quiet)
	s.quiet = nil
}

func (s *Server) KeepClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.quiet == nil || s.arrived || s.stopping || s.closed {
		return false
	}
	s.stopping = true
	close(s.quiet)
	return true
}

// beginCall counts one in-process call; false while the server takes no
// clients.
func (s *Server) beginCall() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastUse = time.Now()
	if s.quiet != nil {
		s.arrived = true
		return false
	}
	s.localCalls++
	return true
}

func (s *Server) endCall() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.localCalls--
	s.lastUse = time.Now()
}

// HoldRequest counts one request served outside a connection, such as a
// connector's over the edge, as open until the returned func runs; false
// while the server takes no clients. It is no use by a member.
func (s *Server) HoldRequest() (func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.quiet != nil {
		s.arrived = true
		return nil, false
	}
	s.localCalls++
	return sync.OnceFunc(func() {
		s.mu.Lock()
		s.localCalls--
		s.mu.Unlock()
	}), true
}

// EdgeConnOpening counts one connection the edge was told to send as open
// until the returned func runs, and as one that came when the server is
// closed to clients. It is no use by a member. trackConn runs the func
// through the connection's EdgeConnCounted while it holds s.mu, so the
// func takes no lock.
func (s *Server) EdgeConnOpening() func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.quiet != nil {
		s.arrived = true
	}
	s.opening.Add(1)
	return sync.OnceFunc(func() { s.opening.Add(-1) })
}

// hostLink counts a worker host's connection, which is no client, until
// the returned func runs.
func (s *Server) hostLink() func() {
	s.mu.Lock()
	s.hostLinks++
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.hostLinks--
		s.mu.Unlock()
	}
}
