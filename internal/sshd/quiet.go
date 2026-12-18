package sshd

import (
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// errClientsClosed refuses an in-process call while the server takes no
// clients because it is about to stop.
func errClientsClosed() *protocol.Error {
	return &protocol.Error{Code: protocol.CodeUnavailable, Message: "the server is stopping because nothing was using it; try again in a few seconds"}
}

// Use reports the client connections and in-process calls open now, the
// links of worker hosts aside, and when a member's connection or call
// last began or ended; zero when none has since the server started. A
// connection still in its handshake is open and is no use yet.
func (s *Server) Use() (open int, last time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns) - s.hostLinks + s.localCalls, s.lastUse
}

// CloseToClients refuses every new connection and in-process call from
// now on and reports true, when none is open; with one open it changes
// nothing. OpenToClients takes them again.
func (s *Server) CloseToClients() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.conns)-s.hostLinks+s.localCalls > 0 {
		return false
	}
	s.quiet = true
	return true
}

func (s *Server) OpenToClients() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.quiet = false
}

// beginCall counts one in-process call; false while the server takes no
// clients.
func (s *Server) beginCall() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.quiet {
		return false
	}
	s.localCalls++
	s.lastUse = time.Now()
	return true
}

func (s *Server) endCall() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.localCalls--
	s.lastUse = time.Now()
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
