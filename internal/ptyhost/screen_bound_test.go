package ptyhost

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"testing"

	xterm "github.com/gitpod-io/xterm-go"
)

func plainTerminal(t *testing.T, cols, rows int) *xterm.Terminal {
	t.Helper()
	plain := xterm.New(xterm.WithCols(cols), xterm.WithRows(rows), xterm.WithScrollback(snapshotScrollback))
	t.Cleanup(plain.Dispose)
	return plain
}

func requireOn(t *testing.T, screen *terminalScreen) {
	t.Helper()
	if screen.term == nil {
		t.Fatalf("screen is off: %v", screen.offReason)
	}
}

// requireSame compares the cells a screen shows and its scrollback with those
// of the library alone.
func requireSame(t *testing.T, screen *terminalScreen, plain *xterm.Terminal) {
	t.Helper()
	requireOn(t, screen)
	if got, want := screen.addon.Serialize(nil), xterm.NewSerializeAddon(plain).Serialize(nil); !bytes.Equal(got, want) {
		at := 0
		for at < min(len(got), len(want)) && got[at] == want[at] {
			at++
		}
		from := max(at-20, 0)
		t.Fatalf("serialized screen differs at byte %d of %d and %d: %.80q, want %.80q", at, len(got), len(want), got[from:], want[from:])
	}
	if screen.term.CursorX() != plain.CursorX() || screen.term.CursorY() != plain.CursorY() {
		t.Fatalf("cursor = %d,%d, want %d,%d", screen.term.CursorX(), screen.term.CursorY(), plain.CursorX(), plain.CursorY())
	}
	got, want := screen.term.Buffer().Lines, plain.Buffer().Lines
	if got.Length() != want.Length() {
		t.Fatalf("screen has %d lines, want %d", got.Length(), want.Length())
	}
	var gotCell, wantCell xterm.CellData
	for y := range want.Length() {
		got, want := got.Get(y), want.Get(y)
		if got.IsWrapped != want.IsWrapped {
			t.Fatalf("line %d is wrapped = %t, want %t", y, got.IsWrapped, want.IsWrapped)
		}
		for x := range plain.Cols() {
			if want.GetBg(x)&xterm.BgFlagHasExtended == 0 {
				continue
			}
			got.LoadCell(x, &gotCell)
			want.LoadCell(x, &wantCell)
			if gotCell.GetUnderlineStyle() != wantCell.GetUnderlineStyle() {
				t.Fatalf("cell %d of line %d has underline style %d, want %d", x, y, gotCell.GetUnderlineStyle(), wantCell.GetUnderlineStyle())
			}
		}
	}
}

// allocated is what call allocates in all, in bytes.
func allocated(call func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	call()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

func longestCell(term *xterm.Terminal) int {
	longest := 0
	for _, buf := range []*xterm.Buffer{term.NormalBuffer(), term.AltBuffer()} {
		for y := range buf.Lines.Length() {
			for x := range term.Cols() {
				longest = max(longest, len(buf.Lines.Get(y).GetString(x)))
			}
		}
	}
	return longest
}

func TestAScreenBoundsRepeatedText(t *testing.T) {
	marks := strings.Repeat("\u0301", 16)
	screen := sizedScreen(t, 120, 30)
	screen.write([]byte("\x1b[?7l\x1b[118G日" + marks + strings.Repeat("\x1b[120G日\x1b[30b", 2)))
	requireOn(t, screen)
	if got := longestCell(screen.term); got > maxCellText {
		t.Fatalf("a cell holds %d bytes, want at most %d", got, maxCellText)
	}
	if got := screen.term.Buffer().Lines.Get(0).GetString(117); !strings.HasPrefix(got, "日"+marks) {
		t.Fatalf("cell = %.60q, want it to begin with its own text", got)
	}

	screen = sizedScreen(t, 120, 30)
	for range 80 {
		screen.write([]byte("e" + strings.Repeat("\u0301", 400) + "\x1b[300b"))
	}
	requireOn(t, screen)
	if screen.combining > maxCombining {
		t.Fatalf("cells hold %d bytes of combining characters, want at most about %d", screen.combining, maxCombining)
	}
}

func TestAScreenRepeatsAfterAResize(t *testing.T) {
	screen, plain := sizedScreen(t, 40, 10), plainTerminal(t, 40, 10)
	step := func(output string) {
		screen.write([]byte(output))
		_, _ = plain.Write([]byte(output))
	}
	step("\x1b[40Ge")
	if err := screen.resize(39, 10); err != nil {
		t.Fatal(err)
	}
	plain.Resize(39, 10)
	step("\u0301\x1b[200b")
	requireSame(t, screen, plain)
	step("\r\nx\x1b[90b")
	requireSame(t, screen, plain)

	if err := screen.resize(38, 10); err != nil {
		t.Fatal(err)
	}
	screen.write([]byte("\x1b[38Ge"))
	if err := screen.resize(37, 10); err != nil {
		t.Fatal(err)
	}
	screen.write([]byte("\u0301\x1b[5000b"))
	requireOn(t, screen)
	if got := longestCell(screen.term); got > maxCellText {
		t.Fatalf("a cell holds %d bytes, want at most %d", got, maxCellText)
	}
}

func TestAScreenBoundsRepeatsInInsertMode(t *testing.T) {
	for _, output := range []string{
		"\x1b[4hx\x1b[90000b", "\x1b[4h日\x1b[90000b", "\x1b[?7l\x1b[4hx\x1b[90000b", "\x1b[?7l\x1b[4h日\x1b[90000b",
		"\x1b[2;5r\x1b[9H\x1b[4hx\x1b[90000b", "\x1b[2;5r\x1b[9H\x1b[4h日\x1b[90000b",
	} {
		for _, buffer := range []string{"", "\x1b[?1049h"} {
			t.Run(fmt.Sprintf("%q", buffer+output), func(t *testing.T) {
				screen, plain := sizedScreen(t, 200, 12), plainTerminal(t, 200, 12)
				before := []byte(buffer + strings.Repeat("some text 日本 ", 100))
				screen.write(before)
				_, _ = plain.Write(before)
				for _, cols := range []int{41, 200} {
					if err := screen.resize(uint(cols), 12); err != nil {
						t.Fatal(err)
					}
					plain.Resize(cols, 12)
					requireSame(t, screen, plain)
					if cols == 200 {
						break
					}
					got := allocated(func() { screen.write([]byte("\r" + output)) })
					all := allocated(func() { _, _ = plain.Write([]byte("\r" + output)) })
					if got > all/4 {
						t.Fatalf("rendering allocated %d KiB, want at most a quarter of the %d KiB all copies take", got>>10, all>>10)
					}
					requireSame(t, screen, plain)
				}
			})
		}
	}
}

func TestAScreenBoundsHyperlinks(t *testing.T) {
	for _, tc := range []struct {
		name, uri string
		count     int
		markers   int
	}{
		{"count", "a", 4000, maxLinkMarkers},
		{"size", strings.Repeat("a", 64<<10), 64, maxLinkBytes >> 16},
		{"size in bytes", strings.Repeat("日", 800), 500, maxLinkBytes / 2400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			screen, plain := sizedScreen(t, 120, 30), plainTerminal(t, 120, 30)
			var output strings.Builder
			for i := range tc.count {
				fmt.Fprintf(&output, "\x1b]8;;%s\x07%d\x1b]8;;\x07 ", tc.uri, i%10)
			}
			for _, step := range []string{output.String(), "\x1b[4mlink\x1b]8;;\x07 text", "\x1b[H\x1b[J\x1b[5Mend"} {
				screen.write([]byte(step))
				_, _ = plain.Write([]byte(step))
				requireSame(t, screen, plain)
				if got := len(screen.term.Buffer().Markers); got > tc.markers {
					t.Fatalf("screen keeps %d line markers, want at most %d", got, tc.markers)
				}
			}
		})
	}
}

func TestAScreenBoundsANarrowingResize(t *testing.T) {
	const cols, rows = 1000, 30
	for _, tc := range []struct {
		name         string
		char         string
		toCols, rows int
	}{
		{"same rows", "a", 16, rows},
		{"more rows", "a", 13, 70},
		{"fewer rows", "a", 12, 9},
		{"wide characters", "日", 11, rows},
	} {
		t.Run(tc.name, func(t *testing.T) {
			screen := sizedScreen(t, cols, rows)
			width := 1
			if tc.char != "a" {
				width = 2
			}
			var want []string
			for i := range rows + snapshotScrollback {
				label := fmt.Sprintf("%04d", i)
				screen.write([]byte(label + strings.Repeat(tc.char, (cols-len(label))/width) + "\r\n"))
				first := (tc.toCols - len(label)) / width
				want = append(want, label+strings.Repeat(tc.char, first))
				for left := (cols-len(label))/width - first; left > 0; left -= tc.toCols / width {
					want = append(want, strings.Repeat(tc.char, min(left, tc.toCols/width)))
				}
			}
			want = append(want, "")
			requireOn(t, screen)
			if got := allocated(func() {
				if err := screen.resize(uint(tc.toCols), uint(tc.rows)); err != nil {
					t.Fatal(err)
				}
			}); got > 48<<20 {
				t.Fatalf("resize allocated %d MiB, want at most 48", got>>20)
			}
			requireOn(t, screen)
			lines := screen.term.Buffer().Lines
			if lines.Length() != tc.rows+snapshotScrollback {
				t.Fatalf("screen has %d lines, want %d", lines.Length(), tc.rows+snapshotScrollback)
			}
			want = want[len(want)-lines.Length():]
			for y, text := range want {
				if got := lines.Get(y).TranslateToString(true, 0, tc.toCols); got != text {
					t.Fatalf("line %d = %q, want %q", y, got, text)
				}
			}
			screen.write([]byte("z"))
			if got := screen.lastLine(); got != "z" {
				t.Fatalf("last line = %q, want z", got)
			}
		})
	}
}

func TestAScreenBoundsCombinedText(t *testing.T) {
	const cols = 120
	cell := "e" + strings.Repeat("\u0301", 300)
	screen, plain := sizedScreen(t, cols, 30), plainTerminal(t, cols, 30)
	title := ""
	screen.term.OnTitleChange(func(to string) { title = to })
	for y := range 200 {
		row := strings.Repeat(cell, cols) + "\x1b]2;e\u0301 " + strings.Repeat("t", 40000) + "\x07"
		screen.write([]byte(row))
		if y < maxCombining/(600*cols) {
			_, _ = plain.Write([]byte(row))
		}
	}
	requireOn(t, screen)
	lines := screen.term.Buffer().Lines
	for y := range maxCombining/(600*cols) - 1 {
		for x := range cols {
			if lines.Get(y).GetString(x) != plain.Buffer().Lines.Get(y).GetString(x) {
				t.Fatalf("cell %d of line %d holds %d bytes, want all %d", x, y, len(lines.Get(y).GetString(x)), len(cell))
			}
		}
	}
	if got := lines.Get(199).GetString(cols - 1); got != "e" {
		t.Fatalf("cell written last = %.20q, want e", got)
	}
	if !strings.HasPrefix(title, "e\u0301 t") {
		t.Fatalf("title = %.20q, want all its characters", title)
	}
	if got := len(makeScreenSnapshot(screen, modeScanner{}, TerminalPosition{}).Data); got > maxCombining+cols*230*4 {
		t.Fatalf("snapshot is %d bytes, want at most %d", got, maxCombining+cols*230*4)
	}
	screen.write([]byte("\x1b[H\x1b[2J\x1b[3J" + cell))
	if got := screen.term.Buffer().Lines.Get(0).GetString(0); got != cell {
		t.Fatalf("cell after a clear holds %d bytes, want %d", len(got), len(cell))
	}

	screen = sizedScreen(t, 120, 30)
	screen.write([]byte("e" + strings.Repeat("\u0301", 600) + "AB"))
	if got, want := screen.term.GetLine(0), "e"+strings.Repeat("\u0301", 511)+"AB"; strings.TrimRight(got, " ") != want {
		t.Fatalf("line holds %d bytes, want %d", len(got), len(want))
	}
	for _, step := range []string{"\x1b[120Ge", "\u009c", "\x1b^message\u009c"} {
		screen.write([]byte(step))
		for range 20 {
			screen.write([]byte(strings.Repeat("\u0301", 200)))
		}
		requireOn(t, screen)
		if got := longestCell(screen.term); got > maxCellText {
			t.Fatalf("after %q a cell holds %d bytes, want at most %d", step, got, maxCellText)
		}
	}
	if err := screen.resize(100, 30); err != nil {
		t.Fatal(err)
	}
	screen.write([]byte(strings.Repeat("\u0301", 4000)))
	requireOn(t, screen)
	if got := longestCell(screen.term); got > maxCellText {
		t.Fatalf("after a resize a cell holds %d bytes, want at most %d", got, maxCellText)
	}
	screen.write([]byte("\r\n\x1b[31mnext"))
	if got := screen.lastLine(); got != "next" {
		t.Fatalf("last line = %q, want next", got)
	}
}

func TestAScreenRendersALongCombinedWrite(t *testing.T) {
	screen := sizedScreen(t, 120, 30)
	calls, longest := 0, 0
	screen.term.OnWriteParsed(func() {
		calls++
		longest = max(longest, longestCell(screen.term))
	})
	output := "e" + strings.Repeat("\u0301", 128<<10)
	screen.write([]byte(output))
	requireOn(t, screen)
	if want := (len(output) + maxRenderPiece - 1) / maxRenderPiece; calls != want {
		t.Fatalf("%d bytes took %d calls, want %d", len(output), calls, want)
	}
	if want := maxCellText + maxRenderPiece; longest > want {
		t.Fatalf("the cell held %d bytes after a call, want at most %d", longest, want)
	}
	if got, want := screen.term.GetLine(0), "e"+strings.Repeat("\u0301", 511); strings.TrimRight(got, " ") != want {
		t.Fatalf("cell holds %d bytes, want %d", len(got), len(want))
	}
}

func TestAScreenBoundsRepeatCounts(t *testing.T) {
	const cols, rows, count = 40, 10, 50000
	for _, tc := range []struct {
		sequence string
		bound    int
	}{
		{"\x1b[%dL", rows}, {"\x1b[%dM", rows}, {"\x1b[%dS", rows}, {"\x1b[%dT", rows}, {"\x1b[%d^", rows},
		{"\x1b[2;8r\x1b[4;1H\x1b[%dM", rows}, {"\x1b[?1049h日\x1b[%dS", rows},
		{"\x1b[%dI", cols}, {"\x1b[%dZ", cols},
		{"x\x1b[%db", count}, {"日\x1b[%db", count}, {"\x1b[3;7r\x1b[7Hx\x1b[%db", count},
	} {
		t.Run(fmt.Sprintf("%q", tc.sequence), func(t *testing.T) {
			whole, split, plain := sizedScreen(t, cols, rows), sizedScreen(t, cols, rows), plainTerminal(t, cols, rows)
			for i := range 25 {
				line := fmt.Appendf(nil, "\r\n\x1b[3%dmline %d 日本\x1b[5;9H", i%8, i)
				whole.write(line)
				split.write(line)
				_, _ = plain.Write(line)
			}
			sequence := fmt.Sprintf(tc.sequence, count)
			if got := allocated(func() { whole.write([]byte(sequence)) }); got > 1<<20 {
				t.Fatalf("rendering allocated %d KiB, want at most 1024", got>>10)
			}
			split.write([]byte(sequence[:len(sequence)-3]))
			split.write([]byte(sequence[len(sequence)-3:]))
			_, _ = plain.Write(fmt.Appendf(nil, tc.sequence, tc.bound))
			requireSame(t, whole, plain)
			requireSame(t, split, plain)
		})
	}
}
