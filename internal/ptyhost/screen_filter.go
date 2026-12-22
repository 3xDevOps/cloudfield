package ptyhost

import (
	"time"
	"unicode/utf8"

	xterm "github.com/gitpod-io/xterm-go"
)

const (
	// maxCombined is how many characters one cell combines with its first.
	// The longest emoji sequences and stacked accents in use need fewer.
	maxCombined = 16
	// screenTailBytes is about how much of the latest output an off screen
	// is read as.
	screenTailBytes = 64 << 10
)

var (
	characters = xterm.NewUnicodeService()
	asciiJoin  = characters.CharProperties('a', 0)
)

// screenTail keeps the latest output in two parts. Each part begins between
// two characters or sequences, so what is kept never begins inside one.
type screenTail struct{ older, newer []byte }

// add keeps p, one character or sequence.
func (t *screenTail) add(p []byte) {
	if len(t.newer) >= screenTailBytes/2 {
		t.older, t.newer = t.newer, t.older[:0]
	}
	t.newer = append(t.newer, p...)
}

func (t *screenTail) appendTo(data []byte) []byte {
	return append(append(data, t.older...), t.newer...)
}

func (s *terminalScreen) parse(codepoint uint32) {
	s.parserCodepoint[0] = codepoint
	parsed := false
	s.guard(func() {
		s.continuationParser.Parse(s.parserCodepoint[:], 1)
		parsed = true
	})
	if !parsed {
		s.continuationParser = xterm.NewEscapeSequenceParser()
	}
}

// printableRun is the length of the plain ASCII text p begins with.
func printableRun(p []byte) int {
	for i, b := range p {
		if b < 0x20 || b > 0x7e {
			return i
		}
	}
	return len(p)
}

// inControlString reports whether text in state is payload that keeps the state.
func inControlString(state xterm.ParserState) bool {
	switch state {
	case xterm.ParserStateOSCString, xterm.ParserStateDCSPassthrough, xterm.ParserStateDCSIgnore,
		xterm.ParserStateSOSPMString, xterm.ParserStateAPCPassthrough:
		return true
	default:
		return false
	}
}

// filter follows p with the continuation parser, keeps it in the tail and
// returns what the library renders of it: whole characters, at most
// maxCombined combined in a cell, and no more of a control string than
// maxSnapshotContinuation.
func (s *terminalScreen) filter(p []byte) []byte {
	out := make([]byte, 0, len(p)+utf8.UTFMax)
	for i := 0; i < len(p); {
		if s.utf8PendingLen == 0 && s.continuationParser.CurrentState() == xterm.ParserStateGround {
			if n := printableRun(p[i:]); n > 0 {
				n = min(n, screenTailBytes/2)
				s.tail.add(p[i : i+n])
				out = append(out, p[i:i+n]...)
				s.join, s.marks = asciiJoin, 0
				i += n
				continue
			}
		}
		if s.utf8PendingLen == 0 && s.continuationOverflow && inControlString(s.continuationParser.CurrentState()) {
			if i += printableRun(p[i:]); i == len(p) {
				break
			}
		}
		b := p[i]
		if s.utf8PendingLen == 0 {
			i++
			if b < 0x80 {
				out = s.filterCodepoint(out, uint32(b), p[i-1:i])
			} else if need := utf8SequenceLength(b); need != 0 {
				// Match xterm-go's decoder: invalid start bytes are ignored.
				s.utf8Pending[0] = b
				s.utf8PendingLen = 1
				s.utf8PendingNeed = need
			}
			continue
		}

		if b&0xc0 != 0x80 {
			// The decoder discards an incomplete sequence and retries this
			// byte as a possible new codepoint.
			s.utf8PendingLen = 0
			s.utf8PendingNeed = 0
			continue
		}
		s.utf8Pending[s.utf8PendingLen] = b
		s.utf8PendingLen++
		i++
		if s.utf8PendingLen < s.utf8PendingNeed {
			continue
		}

		raw := s.utf8Pending[:s.utf8PendingLen]
		codepoint, size := utf8.DecodeRune(raw)
		s.utf8PendingLen = 0
		s.utf8PendingNeed = 0
		if codepoint == utf8.RuneError && size <= 1 {
			// xterm-go skips malformed sequences and does not feed them to
			// the VT parser.
			continue
		}
		if codepoint == '\ufeff' {
			continue
		}
		out = s.filterCodepoint(out, uint32(codepoint), raw)
	}
	return out
}

func (s *terminalScreen) filterCodepoint(out []byte, codepoint uint32, raw []byte) []byte {
	before := s.continuationParser.CurrentState()
	if before == xterm.ParserStateGround && codepoint >= 0xa0 {
		return s.filterPrinted(out, rune(codepoint), raw)
	}
	if codepoint != 0x7f {
		s.join, s.marks = 0, 0
	}
	if before == xterm.ParserStateGround && codepoint != esc && codepoint < 0x80 {
		s.tail.add(raw)
		return append(out, raw...)
	}

	s.parse(codepoint)
	after := s.continuationParser.CurrentState()
	if s.continuationOverflow && after == xterm.ParserStateEscape {
		// ESC ends a control string and may begin the next sequence.
		s.continuation, s.continuationOverflow = s.continuation[:0], false
	}
	s.appendContinuationBytes(raw)
	if s.continuationOverflow && before == after {
		return out
	}
	if after == xterm.ParserStateGround {
		s.tail.add(s.continuation)
		s.continuation = s.continuation[:0]
		s.continuationOverflow = false
		s.continuationState = xterm.ParserStateGround
	}
	return append(out, raw...)
}

func (s *terminalScreen) filterPrinted(out []byte, codepoint rune, raw []byte) []byte {
	// The library passes over a soft hyphen before it looks at what combines.
	if codepoint == 0xad {
		s.tail.add(raw)
		return append(out, raw...)
	}
	properties := characters.CharProperties(codepoint, s.join)
	if !xterm.ExtractShouldJoin(properties) {
		s.join, s.marks = properties, 0
		s.tail.add(raw)
		return append(out, raw...)
	}
	if s.marks == maxCombined {
		return out
	}
	s.join = properties
	s.marks++
	s.tail.newer = append(s.tail.newer, raw...)
	return append(out, raw...)
}

// resizeTerm resizes the library's terminal. A resize lays out the lines of
// the taller size at the width of the wider one, so one that would pass
// maxScreenCells goes through the smaller of both.
func (s *terminalScreen) resizeTerm(cols, rows int) {
	if max(cols, s.term.Cols())*(max(rows, s.term.Rows())+snapshotScrollback) > maxScreenCells {
		s.layOut(min(cols, s.term.Cols()), min(rows, s.term.Rows()))
	}
	s.layOut(cols, rows)
}

func (s *terminalScreen) layOut(cols, rows int) {
	if cols < s.term.Cols() {
		s.trimForReflow(max(cols, xterm.MinimumCols), rows)
	}
	s.term.Resize(cols, rows)
}

// trimForReflow drops the oldest lines that have no room among the lines the
// terminal keeps once they wrap at cols. The library needs all the wrapped
// lines to fit.
func (s *terminalScreen) trimForReflow(cols, rows int) {
	buf := s.term.NormalBuffer()
	total := buf.Lines.Length()
	blankAttr := xterm.DefaultAttrData()
	atBottom := buf.YBase+buf.Y == total-1
	kept, needed, cells, lines := 0, 0, 0, 0
	for y := total - 1; y >= 0; y-- {
		line := buf.Lines.Get(y)
		if line.GetTrimmedLength() > line.Len {
			// The library cannot wrap a line that ends in half a character.
			line.SetCellFromCodepoint(line.Len-1, 0, 1, &blankAttr)
		}
		if lines++; lines == 1 {
			cells = line.GetTrimmedLength()
		} else {
			cells += s.term.Cols()
		}
		if line.IsWrapped && y > 0 {
			continue
		}
		// A wide character that does not fit leaves one cell of a line empty.
		needed += max(lines, 1+(cells-1)/(cols-1))
		// Added rows show earlier lines if the cursor is on the last one, and
		// are blank otherwise.
		blank := max(rows-s.term.Rows(), 0)
		if atBottom {
			blank = max(blank-max(buf.YBase-y, 0), 0)
		}
		blank += max(min(rows, s.term.Rows())-(total-y), 0)
		if needed+blank > rows+snapshotScrollback {
			break
		}
		kept, lines = total-y, 0
	}
	trim := total - kept
	if trim == 0 {
		return
	}
	buf.Lines.TrimStart(trim)
	buf.Y = max(buf.Y-max(trim-buf.YBase, 0), 0)
	buf.YBase = max(buf.YBase-trim, 0)
	buf.YDisp = buf.YBase
	buf.SavedState.Y = max(buf.SavedState.Y-trim, 0)
	for buf.Lines.Length() < buf.YBase+s.term.Rows() {
		buf.Lines.Push(buf.GetBlankLine(&blankAttr, false))
	}
}

// counted lists the control sequences whose cost is their count or the size
// of the whole screen. most is the largest count that still has an effect.
func (s *terminalScreen) counted() map[xterm.FunctionIdentifier]func(count int) (most int) {
	rows := func(int) int { return s.term.Rows() }
	cols := func(int) int { return s.term.Cols() }
	same := func(count int) int { return count }
	return map[xterm.FunctionIdentifier]func(int) int{
		{Final: 'L'}: rows, {Final: 'M'}: rows, {Final: 'S'}: rows, {Final: 'T'}: rows, {Final: '^'}: rows,
		{Final: 'I'}: cols, {Final: 'Z'}: cols,
		{Intermediates: " ", Final: '@'}: cols, {Intermediates: " ", Final: 'A'}: cols,
		{Intermediates: "'", Final: '}'}: cols, {Intermediates: "'", Final: '~'}: cols,
		{Final: 'b'}: s.repeats,
		{Final: 'J'}: same, {Prefix: '?', Final: 'J'}: same,
		{Prefix: '?', Final: 'h'}: same, {Prefix: '?', Final: 'l'}: same,
	}
}

// repeats is a count of the preceding character that leaves the cursor and
// the visible screen as count does.
func (s *terminalScreen) repeats(count int) int {
	cells := s.term.Rows() * s.term.Cols()
	if count <= cells {
		return count
	}
	buf := s.term.Buffer()
	width := 1
	if line := buf.Lines.Get(buf.YBase + buf.Y); buf.X > 0 && line.GetWidth(buf.X-1) == 0 {
		width = 2
	}
	return cells + (count-cells)%(s.term.Cols()/width)
}

// boundCounts caps those counts, and passes over the sequences once the write
// is past its deadline. No reader of the screen uses hyperlinks, which the
// library keeps for as long as their line, so it is given none.
func (s *terminalScreen) boundCounts() {
	late := func() bool { return time.Now().After(s.deadline) }
	for id, most := range s.counted() {
		s.term.RegisterCsiHandler(id, func(params *xterm.Params) bool {
			if late() {
				return true
			}
			count := int(params.Params[0])
			params.Params[0] = int32(min(count, most(count)))
			return false
		})
	}
	s.term.RegisterEscHandler(xterm.FunctionIdentifier{Final: 'c'}, late)
	s.term.RegisterEscHandler(xterm.FunctionIdentifier{Intermediates: "#", Final: '8'}, late)
	s.term.RegisterOscHandler(8, xterm.NewOscStringHandler(func(string) bool { return true }))
}
