package ptyhost

import (
	"math"
	"strings"
	"unicode/utf8"

	xterm "github.com/gitpod-io/xterm-go"
)

const (
	// maxRenderPiece is the most output one call into the library renders, as
	// much as one read of a terminal's output.
	maxRenderPiece = 32 << 10

	// maxCellText is the bytes of text one cell keeps, more than 250 combining
	// characters. Unicode's stream-safe format has at most 30 in a row.
	maxCellText = 1 << 10
	// maxCombining is the bytes of combining characters that all the cells of
	// a screen and its scrollback keep: 300 a cell at 120x30.
	maxCombining = 8 << 20

	// maxLinkMarkers is the number of line markers, and maxLinkBytes the bytes
	// of links, at which the library forgets the links it has.
	maxLinkMarkers = 1 << 10
	maxLinkBytes   = 1 << 20

	// maxReflowBytes is the most memory that a resize to fewer columns takes,
	// by estimate, for the lines the library adds. The estimate for a full
	// 1000x100 screen with its scrollback is a third of it at 80 columns.
	maxReflowBytes = 128 << 20
)

var characters = xterm.NewUnicodeService()

// bound registers what the screen does ahead of the library for the sequences
// whose work or memory is their count.
func (s *terminalScreen) bound() {
	t := s.term
	// A count past the rows, or the columns, does what that many do.
	lines := func(params *xterm.Params) bool {
		params.Params[0] = min(params.Params[0], int32(t.Rows()))
		return false
	}
	tabs := func(params *xterm.Params) bool {
		params.Params[0] = min(params.Params[0], int32(t.Cols()))
		return false
	}
	for _, final := range []byte{'L', 'M', 'S', 'T', '^'} {
		t.RegisterCsiHandler(xterm.FunctionIdentifier{Final: final}, lines)
	}
	for _, final := range []byte{'I', 'Z'} {
		t.RegisterCsiHandler(xterm.FunctionIdentifier{Final: final}, tabs)
	}
	t.RegisterCsiHandler(xterm.FunctionIdentifier{Final: 'b'}, func(params *xterm.Params) bool {
		params.Params[0] = int32(s.repeats(max(int(params.Params[0]), 1)))
		return false
	})
	t.RegisterOscHandler(8, &linkBound{term: t})
}

// repeats is how many of count copies the library is to print. The screen, its
// scrollback and the cursor are as after count copies, except that a cell has
// at most maxCellText, and that copies whose combining characters would pass
// maxCombining are of the character without them.
//
// With the cursor in the last column after a resize, a cell before it that
// holds only combining characters can stop the copies of its neighbor early.
func (s *terminalScreen) repeats(count int) int {
	buf, cols := s.term.Buffer(), s.term.Cols()
	line := buf.Lines.Get(buf.YBase + buf.Y)
	if line == nil {
		return count
	}
	last := max(buf.X-1, 0)
	lead := max(last-1, 0)
	width := 1
	if line.GetWidth(last) != 1 {
		width = 2
	}
	wraps, insert := s.term.DecPrivateModes().Wraparound, s.term.Modes().InsertMode
	// The library reads the last character from the cell its width leads to.
	// In the last column that can be either cell, as the cursor stays there
	// after a wide character that does not fit, or a resize.
	sources := []int{last, lead}
	if buf.X != cols-1 || (!s.resized && (wraps || width == 2)) {
		sources = sources[width-1 : width]
	}

	// Past settled copies, period more leave everything as it is. Past filled
	// copies, the cell they combine into has its maxCellText.
	settled, period, filled := 0, 1, math.MaxInt
	combining := 0
	for _, x := range sources {
		cutCell(line, x, maxCellText)
		text := line.GetString(x)
		if text == "" {
			continue
		}
		base, size := utf8.DecodeRuneInString(text)
		combining = max(combining, len(text)-size)
		switch wide := characters.Wcwidth(base); {
		case wide == 0:
			filled = min(filled, maxCellText/len(text)+1)
		case wraps:
			// The copies go down the screen, then scroll everything before
			// them out of the scrollback. From then on they only move the
			// cursor along its row.
			perRow := cols / wide
			most := (2*s.term.Rows() + snapshotScrollback + 1) * perRow
			if insert {
				// The alternate screen keeps the columns it had when it was
				// wider, and these copies move them.
				most += maxScreenCols
			}
			settled = max(settled, most)
			if period%perRow != 0 {
				period *= perRow
			}
		case wide == 1:
			// Past the last column, a copy is written over the one before it,
			// and in insert mode moves the columns kept from a wider screen.
			settled = max(settled, line.Len-buf.X+1)
		default:
			// Past the last column, only what follows the first character of
			// a copy is kept, combined into the copy before it.
			settled = max(settled, (cols-buf.X)/2+1)
			if size < len(text) {
				filled = min(filled, (cols-buf.X)/2+maxCellText/(len(text)-size)+1)
			}
		}
	}
	if filled < math.MaxInt {
		count = min(count, filled)
	} else if count > settled {
		count = settled + (count-settled)%period
	}
	if combining == 0 {
		return count
	}
	added := min(count, buf.Lines.MaxLength()*cols) * combining
	s.repeated = true
	if s.combining+added > maxCombining && !s.full {
		s.boundCells()
		s.full = s.combining+added > maxCombining
	}
	if s.combining+added > maxCombining {
		for _, x := range sources {
			cutCell(line, x, 0)
		}
		return count
	}
	s.combining += added
	return count
}

// cutCell keeps the first whole characters of a cell's combined text within
// size bytes, and always its first character.
func cutCell(line *xterm.BufferLine, x, size int) {
	if line.IsCombined(x) == 0 || len(line.GetString(x)) <= size {
		return
	}
	var cell xterm.CellData
	line.LoadCell(x, &cell)
	text := cell.CombinedData
	_, first := utf8.DecodeRuneInString(text)
	size = max(size, first)
	for !utf8.RuneStart(text[size]) {
		size--
	}
	cell.CombinedData = strings.Clone(text[:size])
	line.SetCell(x, &cell)
}

// render renders p, at most maxRenderPiece, and follows it. While the screen
// has maxCombining, or p would pass it, p's own combining characters are left
// out, and the cells there are stay as they are.
func (s *terminalScreen) render(p []byte) {
	added := combiningBytes(p)
	s.repeated, s.full = false, false
	if added > 0 && s.combining+added > maxCombining {
		s.guard(s.boundCells)
	}
	s.leaveOut = s.term != nil && added > 0 && s.combining+added > maxCombining
	follow := p
	if s.leaveOut {
		s.left = s.left[:0]
		s.trackContinuation(p)
		follow, p, added = nil, append(s.left, s.utf8Pending[:s.utf8PendingLen]...), 0
	}
	if s.term != nil {
		s.combining += added
		s.guard(func() {
			_, _ = s.term.Write(p)
			if added > 0 || s.repeated {
				s.boundCells()
			}
		})
		s.resized = false
	}
	s.leaveOut = false
	s.trackContinuation(follow)
}

// boundCells cuts every cell to maxCellText and measures the combining
// characters the cells then hold.
func (s *terminalScreen) boundCells() {
	s.combining = 0
	for _, buf := range []*xterm.Buffer{s.term.NormalBuffer(), s.term.AltBuffer()} {
		for y := range buf.Lines.Length() {
			line := buf.Lines.Get(y)
			for x := range line.Len {
				if line.IsCombined(x) == 0 {
					continue
				}
				cutCell(line, x, maxCellText)
				text := line.GetString(x)
				_, size := utf8.DecodeRuneInString(text)
				s.combining += len(text) - size
			}
		}
	}
}

func combines(char rune) bool {
	return char >= utf8.RuneSelf && characters.Wcwidth(char) == 0
}

// combiningBytes is the most bytes of combining characters that p adds. A byte
// of a character that p does not hold whole counts.
func combiningBytes(p []byte) (size int) {
	for i := 0; i < len(p); {
		if p[i] < utf8.RuneSelf {
			i++
			continue
		}
		char, n := utf8.DecodeRune(p[i:])
		if n == 1 || combines(char) {
			size += n
		}
		i += n
	}
	return size
}

// followText keeps text, whole characters outside a control sequence.
func (s *terminalScreen) followText(text []byte) {
	s.tail.addText(text)
	if !s.leaveOut {
		return
	}
	for len(text) > 0 {
		char, size := utf8.DecodeRune(text)
		if !combines(char) {
			s.left = append(s.left, text[:size]...)
		}
		text = text[size:]
	}
}

// compact copies the lines, which leaves behind the memory a line keeps of
// columns it no longer has.
func (s *terminalScreen) compact() {
	for _, buf := range []*xterm.Buffer{s.term.NormalBuffer(), s.term.AltBuffer()} {
		for y := range buf.Lines.Length() {
			buf.Lines.Set(y, buf.Lines.Get(y).Clone())
		}
	}
}

// linkBound has the library forget the links it has when a new one finds
// maxLinkMarkers, or passes maxLinkBytes with them. The linked text keeps its
// look and the cursor its place. A snapshot holds no addresses of links, with
// or without this.
type linkBound struct {
	term      *xterm.Terminal
	kept, new int // bytes of the links the library has, and of the new one
}

func (l *linkBound) Start() { l.new = 0 }

func (l *linkBound) Put(data []uint32, start, end int) {
	for _, char := range data[start:end] {
		l.new += utf8.RuneLen(rune(char))
	}
}

func (l *linkBound) End(bool) bool {
	if l.kept+l.new > maxLinkBytes || len(l.term.Buffer().Markers) >= maxLinkMarkers {
		l.term.NormalBuffer().ClearAllMarkers()
		l.term.AltBuffer().ClearAllMarkers()
		l.kept = 0
	}
	l.kept += l.new
	return false
}

// boundReflow runs before a resize. The library wraps all lines, also those
// for which the terminal has no room. When that takes more than
// maxReflowBytes, the lines above the newest that fit are blanked first, and
// the line at that edge keeps its end.
func (s *terminalScreen) boundReflow(cols, rows int) {
	buf := s.term.NormalBuffer()
	oldCols, oldRows := buf.Cols(), buf.Rows()
	cols, rows = max(cols, xterm.MinimumCols), max(rows, xterm.MinimumRows)
	if cols >= oldCols {
		return
	}
	cursor, end := buf.YBase+buf.Y, buf.Lines.Length()
	room := rows + snapshotScrollback
	if below := end - 1 - cursor; rows < oldRows {
		// The library first removes this many lines below the cursor.
		end -= min(oldRows-rows, below)
	} else if below > 0 {
		room -= rows - oldRows
	} else {
		// With the cursor on the last line, scrollback fills added rows.
		room -= max(rows-oldRows-buf.YBase, 0)
	}

	// group returns the wrapped lines that end before end, the index of the
	// first, and how many rows they take. The cursor's lines stay as they are.
	group := func(end int) (lines []*xterm.BufferLine, first, wrapped int) {
		first = end - 1
		for first > 0 && buf.Lines.Get(first).IsWrapped {
			first--
		}
		for y := first; y < end; y++ {
			lines = append(lines, buf.Lines.Get(y))
		}
		if first <= cursor && cursor < end {
			return lines, first, len(lines)
		}
		wrapped, _, _ = wrap(lines, cols, math.MaxInt)
		return lines, first, wrapped
	}
	added := 0
	for y := end; y > 0; {
		lines, first, wrapped := group(y)
		added += max(wrapped-len(lines), 0)
		y = first
	}
	const cellBytes, lineBytes = 12, 512
	if added*(oldCols*cellBytes+lineBytes) <= maxReflowBytes {
		return
	}

	attr := xterm.DefaultAttrData()
	top := end
	for top > 0 {
		lines, first, wrapped := group(top)
		if wrapped <= room || (first <= cursor && cursor < top) {
			room = max(room-wrapped, 0)
			top = first
			continue
		}
		if room > 0 {
			kept := lastRows(lines, wrapped-room, cols, func() *xterm.BufferLine { return buf.GetBlankLine(&attr, true) })
			top -= len(kept)
			for i, line := range kept {
				buf.Lines.Set(top+i, line)
			}
		}
		break
	}
	for y := range top {
		line := buf.Lines.Get(y)
		line.Fill(buf.GetNullCell(&attr), false)
		line.IsWrapped = false
	}
}

// wrap follows how the library wraps lines, which are one wrapped line, into
// rows of cols cells. It returns the number of rows, at most limit, and the
// line and cell at which they end.
func wrap(lines []*xterm.BufferLine, cols, limit int) (rows, i, x int) {
	for left := cols; i < len(lines) && rows < limit; {
		n := min(left, wrappedLength(lines, i)-x)
		x += n
		left -= n
		if left == 0 && lines[i].GetWidth(x-1) == 2 {
			x--
		}
		if x == wrappedLength(lines, i) {
			i, x = i+1, 0
		}
		if left == 0 || (i == len(lines) && (left < cols || rows == 0)) {
			rows++
			left = cols
		}
	}
	return rows, i, x
}

// wrappedLength is how many cells of one line of a wrapped line hold its
// text. The last cell is empty if the wide character after it did not fit.
func wrappedLength(lines []*xterm.BufferLine, i int) int {
	line := lines[i]
	if i == len(lines)-1 {
		return line.GetTrimmedLength()
	}
	if last := line.Len - 1; line.HasContent(last) == 0 && line.GetWidth(last) == 1 && lines[i+1].GetWidth(0) == 2 {
		return last
	}
	return line.Len
}

// lastRows returns the text of lines, which are one wrapped line, without the
// first skip rows of cols cells that it wraps into.
func lastRows(lines []*xterm.BufferLine, skip, cols int, newLine func() *xterm.BufferLine) (kept []*xterm.BufferLine) {
	_, i, x := wrap(lines, cols, skip)
	to := lines[0].Len
	var cell xterm.CellData
	for ; i < len(lines); i, x = i+1, 0 {
		for ; x < wrappedLength(lines, i); x++ {
			if to == lines[0].Len {
				kept, to = append(kept, newLine()), 0
			}
			kept[len(kept)-1].SetCell(to, lines[i].LoadCell(x, &cell))
			to++
		}
	}
	if len(kept) > 0 {
		kept[0].IsWrapped = false
	}
	return kept
}
