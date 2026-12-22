package ptyhost

import (
	"log/slog"
	"runtime/debug"
)

// screenTailBytes is the raw output an off screen is read as.
const screenTailBytes = 64 << 10

// guard runs one call into the terminal library. A screen whose call fails is
// off from then on: its snapshot is the tail of the raw output it was given.
func (s *terminalScreen) guard(call func()) {
	defer func() {
		if err := recover(); err != nil {
			s.turnOff(err)
		}
	}()
	call()
}

func (s *terminalScreen) turnOff(reason any) {
	s.term, s.addon = nil, nil
	s.offReason, s.offStack = reason, debug.Stack()
	s.logOff()
}

// logAs names the session that owns the screen, so that the screen going off
// is logged once, also when it went off while it was restored.
func (s *terminalScreen) logAs(session SessionKey) {
	s.session = session
	s.logOff()
}

func (s *terminalScreen) logOff() {
	if s.session != "" && s.offReason != nil {
		slog.Error("ptyhost: the session's screen is off", "session", s.session, "err", s.offReason, "stack", string(s.offStack))
	}
}
