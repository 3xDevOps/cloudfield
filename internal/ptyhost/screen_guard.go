package ptyhost

import (
	"log/slog"
	"runtime/debug"
	"unicode/utf8"
)

// screenTailPart is the size at which screenTail starts a new part.
const screenTailPart = 32 << 10

// screenTail keeps the latest output in two parts. Each part begins between
// two characters or control sequences, so what is kept never begins inside
// one.
type screenTail struct{ older, newer []byte }

// add keeps p, one character or one whole control sequence. It passes over a
// sequence longer than a part.
func (t *screenTail) add(p []byte) {
	if len(p) > screenTailPart {
		return
	}
	if len(t.newer) >= screenTailPart {
		t.older, t.newer = t.newer, t.older[:0]
	}
	t.newer = append(t.newer, p...)
}

// addText keeps p, whole characters without a control sequence.
func (t *screenTail) addText(p []byte) {
	for len(p) > screenTailPart {
		n := screenTailPart
		for n > screenTailPart-utf8.UTFMax && !utf8.RuneStart(p[n]) {
			n--
		}
		t.add(p[:n])
		p = p[n:]
	}
	t.add(p)
}

func (t *screenTail) appendTo(data []byte) []byte {
	return append(append(data, t.older...), t.newer...)
}

// guard runs one call into the terminal library. A screen whose call does not
// complete is off from then on: its snapshot is the tail of the output it was
// given.
func (s *terminalScreen) guard(call func()) {
	defer func() {
		if err := recover(); err != nil {
			s.turnOff(err)
		}
	}()
	call()
}

// turnOff keeps the first reason.
func (s *terminalScreen) turnOff(reason any) {
	if s.offReason != nil {
		return
	}
	s.term, s.addon = nil, nil
	s.offReason, s.offStack = reason, debug.Stack()
	s.logOff()
}

// logAs names the session that owns the screen. The screen going off is
// logged once under that name, also when it went off before it had one.
func (s *terminalScreen) logAs(session SessionKey) {
	s.session = session
	s.logOff()
}

func (s *terminalScreen) logOff() {
	if s.session != "" && s.offReason != nil {
		slog.Error("ptyhost: the session's screen is off", "session", s.session, "err", s.offReason, "stack", string(s.offStack))
	}
}
