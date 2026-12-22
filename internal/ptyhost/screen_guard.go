package ptyhost

import (
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"
	"unicode/utf8"
)

const (
	// screenBudget is how long one write may render, or one snapshot take,
	// before the screen goes off. The largest write, maxClientBuffer of plain
	// output, takes a small part of it.
	screenBudget = 2 * time.Second
	// screenWritePiece is how much the library renders between two looks at
	// the clock: a call into it cannot be interrupted.
	screenWritePiece = 1 << 10
)

// render feeds p, whole characters, to the library within the write budget.
func (s *terminalScreen) render(p []byte) {
	s.deadline = time.Now().Add(s.budget)
	for len(p) > 0 && s.term != nil {
		n := min(len(p), screenWritePiece)
		for n < len(p) && !utf8.RuneStart(p[n]) {
			n++
		}
		piece := p[:n]
		p = p[n:]
		s.guard(func() { _, _ = s.term.Write(piece) })
		if s.term != nil && time.Now().After(s.deadline) {
			s.turnOff(fmt.Errorf("ptyhost: rendering one write took longer than %s", s.budget))
		}
	}
}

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
	if s.offReason != nil {
		return
	}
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
