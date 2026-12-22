package ptyhost

import (
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"
	"unicode/utf8"

	xterm "github.com/gitpod-io/xterm-go"
)

const (
	// screenTailBytes is the raw output an off screen is read as.
	screenTailBytes = 64 << 10
	// screenWriteBudget is how long one write may render before the screen
	// goes off. The largest one, maxClientBuffer of plain output, takes a
	// small part of it.
	screenWriteBudget = 2 * time.Second
	// screenWritePiece is how much the library renders between two looks at
	// the clock: a call into it cannot be interrupted.
	screenWritePiece = 1 << 10
)

// render feeds p to the library within the write budget.
func (s *terminalScreen) render(p []byte) {
	s.deadline = time.Now().Add(s.budget)
	for len(p) > 0 && s.term != nil {
		piece := p[:min(len(p), screenWritePiece)]
		p = p[len(piece):]
		s.guard(func() { _, _ = s.term.Write(piece) })
		if s.term != nil && time.Now().After(s.deadline) {
			s.turnOff(fmt.Errorf("ptyhost: rendering one write took longer than %s", s.budget))
		}
	}
}

// boundCounts caps the count of every sequence the library repeats a step
// for. Past the size of the screen a further step changes nothing, apart from
// a repeated character, which a terminal repeats at most once per cell.
func (s *terminalScreen) boundCounts() {
	rows := func() int { return s.term.Rows() }
	cols := func() int { return s.term.Cols() }
	for final, bound := range map[byte]func() int{
		'L': rows, 'M': rows, 'S': rows, 'T': rows, '^': rows,
		'I': cols, 'Z': cols,
		'b': s.repeatBound,
	} {
		s.term.RegisterCsiHandler(xterm.FunctionIdentifier{Final: final}, func(params *xterm.Params) bool {
			most := bound()
			if most == 0 || time.Now().After(s.deadline) {
				return true
			}
			params.Params[0] = min(params.Params[0], int32(most))
			return false
		})
	}
}

// repeatBound counts the characters a cell combines, as each repeat of the
// cell renders them all.
func (s *terminalScreen) repeatBound() int {
	buf := s.term.Buffer()
	line := buf.Lines.Get(buf.YBase + buf.Y)
	longest := 1
	for x := max(buf.X-2, 0); x < buf.X; x++ {
		longest = max(longest, utf8.RuneCountInString(line.GetString(x)))
	}
	return s.term.Rows() * s.term.Cols() / longest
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
