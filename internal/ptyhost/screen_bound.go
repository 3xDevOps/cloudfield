package ptyhost

import (
	"errors"
	"math"
	"strings"
	"unicode/utf8"

	xterm "github.com/gitpod-io/xterm-go"
)

const (
	// maxWriteWork is how many cells the control sequences of one write may
	// touch, and maxWriteWorkPerByte how many more each of its bytes adds. A
	// 120x30 screen is cleared 74,000 times within it.
	maxWriteWork        = 1 << 28
	maxWriteWorkPerByte = 1 << 8
	// repeatWork is the work of repeating one byte of text, and moveWork that
	// of moving one cell along its row, in cells cleared.
	repeatWork = 16
	moveWork   = 4
	// maxInsertMoves is how many cells one repeat sequence may move in insert
	// mode. A 120x30 screen and its scrollback are filled with a ninth of it.
	maxInsertMoves = 1 << 25

	// maxCellText is the bytes of text one cell keeps, more than 250 combining
	// marks. Unicode's stream-safe format has at most 30 in a row.
	maxCellText = 1 << 10
	// maxCombinedText is the bytes of text all cells with combined characters
	// keep: 300 for each cell of a 120x30 screen and its scrollback.
	maxCombinedText = 8 << 20

	// maxLinkMarkers and maxLinkBytes are what the library keeps of links.
	maxLinkMarkers = 1 << 10
	maxLinkBytes   = 1 << 20

	// maxReflowBytes is the memory a resize to fewer columns may take for the
	// lines it adds. A full 1000x100 screen with its scrollback takes a third
	// of it at 80 columns.
	maxReflowBytes = 128 << 20
)

var (
	errWriteWork = errors.New("ptyhost: one write asks for more work than a screen does")
	characters   = xterm.NewUnicodeService()
)

// spend takes cells from the work of the current write. A write that asks for
// more than its work turns the screen off.
func (s *terminalScreen) spend(cells int) {
	if s.work -= cells; s.work < 0 {
		panic(errWriteWork)
	}
}

// bound registers what the screen does ahead of the library for the sequences
// whose work or memory is not in proportion to their length.
func (s *terminalScreen) bound() {
	t := s.term
	// A count past the rows, or the columns, does what that many do.
	lines := func(params *xterm.Params) bool {
		params.Params[0] = min(params.Params[0], int32(t.Rows()))
		s.spend(max(int(params.Params[0]), 1) * (2*t.Rows() + t.Cols() + 4*len(t.Buffer().Markers)))
		return false
	}
	tabs := func(params *xterm.Params) bool {
		params.Params[0] = min(params.Params[0], int32(t.Cols()))
		s.spend(t.Cols())
		return false
	}
	screen := func() bool {
		s.spend(t.Rows() * t.Cols())
		return false
	}
	for _, final := range []byte{'L', 'M', 'S', 'T', '^'} {
		t.RegisterCsiHandler(xterm.FunctionIdentifier{Final: final}, lines)
	}
	for _, final := range []byte{'I', 'Z'} {
		t.RegisterCsiHandler(xterm.FunctionIdentifier{Final: final}, tabs)
	}
	for _, id := range []xterm.FunctionIdentifier{
		{Intermediates: " ", Final: '@'}, {Intermediates: " ", Final: 'A'},
		{Intermediates: "'", Final: '}'}, {Intermediates: "'", Final: '~'},
	} {
		t.RegisterCsiHandler(id, func(*xterm.Params) bool {
			s.spend(moveWork * t.Rows() * t.Cols())
			return false
		})
	}
	for _, prefix := range []byte{0, '?'} {
		t.RegisterCsiHandler(xterm.FunctionIdentifier{Prefix: prefix, Final: 'J'}, func(*xterm.Params) bool { return screen() })
	}
	for _, final := range []byte{'h', 'l'} {
		t.RegisterCsiHandler(xterm.FunctionIdentifier{Prefix: '?', Final: final}, func(params *xterm.Params) bool {
			for _, mode := range params.Params[:params.Length] {
				if mode == 47 || mode == 1047 || mode == 1049 {
					return screen()
				}
			}
			return false
		})
	}
	t.RegisterEscHandler(xterm.FunctionIdentifier{Final: 'c'}, screen)
	t.RegisterEscHandler(xterm.FunctionIdentifier{Intermediates: "#", Final: '8'}, screen)
	t.RegisterCsiHandler(xterm.FunctionIdentifier{Final: 'b'}, func(params *xterm.Params) bool {
		params.Params[0] = int32(s.repeats(max(int(params.Params[0]), 1)))
		return false
	})
	t.RegisterOscHandler(8, &linkBound{term: t})
}

// repeats is how many of count copies the library is to print. The screen, its
// scrollback and the cursor are as after count copies, except that
//   - a cell the copies combine into stops growing at about maxCellText,
//   - copies that together pass maxCombinedText have an equal share of it,
//   - insert mode stops after maxInsertMoves,
//   - in the last column, in the first write after a resize, they stop as soon
//     as copies of either cell before the cursor would.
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

	perRow := cols / width
	if most := (2*s.term.Rows() + snapshotScrollback + 1) * perRow; count > most {
		// This many go down the screen, then scroll everything before them out
		// of the scrollback. More only move the cursor along its row.
		count = most + (count-most)%perRow
	}
	if insert {
		count = min(count, maxInsertMoves/cols)
	}
	longest, most := 1, 0
	for _, x := range sources {
		cutCell(line, x, maxCellText)
		text := line.GetString(x)
		if text == "" {
			continue
		}
		longest = max(longest, len(text))
		base, size := utf8.DecodeRuneInString(text)
		useful := count
		switch wide := characters.Wcwidth(base); {
		case wide == 0:
			// Such copies all combine into one cell.
			useful = maxCellText/len(text) + 1
		case wraps, wide == 1 && insert:
		case wide == 1:
			// Past the last column a copy is written over the one before it.
			// In insert mode it also moves cells past that column, which the
			// alternate screen keeps when it gets narrower.
			useful = cols - buf.X + 1
		default:
			// Past the last column what follows the first character of a copy
			// combines into the one before it.
			useful = (cols-buf.X)/2 + maxCellText/max(len(text)-size, 1) + 1
		}
		// A cell the cursor left in a resize can hold any text.
		if most == 0 || (useful < most) == s.resized {
			most = useful
		}
	}
	if most > 0 {
		count = min(count, most)
	}
	if count*longest > maxCombinedText {
		longest = maxCombinedText / count
		for _, x := range sources {
			cutCell(line, x, longest)
		}
	}

	work := repeatWork * longest
	if insert {
		work += moveWork * cols
	}
	s.spend(count * work)
	s.unchecked += count * longest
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

// boundText runs after a write of size bytes. The cell the next character may
// combine with keeps maxCellText. Once all the combined text passes
// maxCombinedText, each cell keeps an equal share of that.
func (s *terminalScreen) boundText(size int) {
	buf := s.term.Buffer()
	if line := buf.Lines.Get(buf.YBase + buf.Y); line != nil {
		for x := max(buf.X-2, 0); x < buf.X; x++ {
			cutCell(line, x, maxCellText)
		}
	}
	if s.unchecked += size; s.unchecked < maxCombinedText/2 {
		return
	}
	s.unchecked = 0
	total, cells := 0, 0
	each := func(visit func(line *xterm.BufferLine, x int)) {
		for _, buf := range []*xterm.Buffer{s.term.NormalBuffer(), s.term.AltBuffer()} {
			for y := range buf.Lines.Length() {
				line := buf.Lines.Get(y)
				for x := range line.Len {
					visit(line, x)
				}
			}
		}
	}
	each(func(line *xterm.BufferLine, x int) {
		cells++
		if line.IsCombined(x) != 0 {
			total += len(line.GetString(x))
		}
	})
	if total > maxCombinedText {
		each(func(line *xterm.BufferLine, x int) { cutCell(line, x, maxCombinedText/cells) })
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

// linkBound has the library forget its links, but not how their text looks,
// once they pass maxLinkMarkers or maxLinkBytes. Nothing reads a link's
// address from the screen.
type linkBound struct {
	term  *xterm.Terminal
	bytes int
}

func (l *linkBound) Start() {}

func (l *linkBound) Put(_ []uint32, start, end int) { l.bytes += end - start }

func (l *linkBound) End(bool) bool {
	if l.bytes > maxLinkBytes || len(l.term.Buffer().Markers) >= maxLinkMarkers {
		l.term.NormalBuffer().ClearAllMarkers()
		l.term.AltBuffer().ClearAllMarkers()
		l.bytes = 0
	}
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
