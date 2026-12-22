package ptyhost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	xterm "github.com/gitpod-io/xterm-go"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func numberedScreen(t *testing.T) *terminalScreen {
	t.Helper()
	screen, err := newTerminalScreen(40, 10)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(screen.dispose)
	for i := range 25 {
		screen.write(fmt.Appendf(nil, "\r\n\x1b[3%dmline %d 日本", i%8, i))
	}
	screen.write([]byte("\x1b[5;9H"))
	return screen
}

func TestAScreenBoundsRepeatCounts(t *testing.T) {
	const cols, rows = 40, 10
	for _, tc := range []struct {
		sequence string
		bound    int
	}{
		{"\x1b[%dL", rows},
		{"\x1b[%dM", rows},
		{"\x1b[%dS", rows},
		{"\x1b[%dT", rows},
		{"\x1b[%d^", rows},
		{"\x1b[2;8r\x1b[4;1H\x1b[%dM", rows},
		{"\x1b[%dI", cols},
		{"\x1b[%dZ", cols},
		{"x\x1b[%db", cols*rows + (10000000-cols*rows)%cols},
		{"日\x1b[%db", cols*rows + (10000000-cols*rows)%(cols/2)},
		{"\x1b[%d@", cols},
		{"\x1b[%dP", cols},
		{"\x1b[%dX", cols},
		{"\x1b[%dA", rows},
		{"\x1b[%dB", rows},
		{"\x1b[%dC", cols},
		{"\x1b[%dD", cols},
		{"\x1b[%d @", cols},
		{"\x1b[%d A", cols},
		{"\x1b[%d'}", cols},
		{"\x1b[%d'~", cols},
	} {
		t.Run(fmt.Sprintf("%q", tc.sequence), func(t *testing.T) {
			whole, split, bounded := numberedScreen(t), numberedScreen(t), numberedScreen(t)
			sequence := fmt.Sprintf(tc.sequence, 10000000)
			start := time.Now()
			whole.write([]byte(sequence))
			split.write([]byte(sequence[:len(sequence)-5]))
			split.write([]byte(sequence[len(sequence)-5:]))
			if took := time.Since(start); took > time.Second {
				t.Fatalf("rendering took %s, want under a second", took)
			}
			bounded.write(fmt.Appendf(nil, tc.sequence, tc.bound))
			for _, screen := range []*terminalScreen{whole, split, bounded} {
				if screen.term == nil {
					t.Fatalf("screen is off: %v", screen.offReason)
				}
			}
			assertEquivalentScreen(t, bounded.term, whole.term)
			assertEquivalentScreen(t, bounded.term, split.term)
		})
	}
}

func TestAScreenKeepsOrdinarySequences(t *testing.T) {
	for _, output := range []string{
		"\x1b[3L", "\x1b[M", "\x1b[0M", "\x1b[2S", "\x1b[4T", "\x1b[2I", "a\tb\x1b[Z", "─\x1b[20b", "日\x1b[5b", "e\u0301\x1b[3b",
		"\x1b[38;2;250;10;30mcolor\x1b[0m", "\x1b[1;4:3mstyled", "\x1b[2;6r\x1b[3;1H\x1b[2L", "\x1b[?1049hfull\x1b[?1049l",
		"\x1b]2;" + strings.Repeat("t", 3*screenWritePiece) + "\x07text", "a\u00ad\u0301b\x7f\u0301c", "👨\u200d👩\u200d👧\u200d👦 e\u0301\u0323",
		strings.Repeat("\x1b[32mword 日本 \x1b[0m", screenWritePiece/4),
	} {
		screen := numberedScreen(t)
		plain := xterm.New(xterm.WithCols(40), xterm.WithRows(10), xterm.WithScrollback(snapshotScrollback))
		t.Cleanup(plain.Dispose)
		_, _ = plain.Write(screen.tail.appendTo(nil))
		_, _ = plain.Write([]byte(output))
		screen.write([]byte(output))
		if screen.term == nil {
			t.Fatalf("screen is off after %.40q: %v", output, screen.offReason)
		}
		assertEquivalentScreen(t, plain, screen.term)
	}
}

func TestAScreenIsOffPastItsWriteBudget(t *testing.T) {
	h, _ := newTestHost(t)
	run := domain.RunID("run-budget")
	att := newFakeAtt()
	if err := h.StartSession(context.Background(), RunSession(run), att); err != nil {
		t.Fatal(err)
	}
	s := h.lookup(RunSession(run))
	calls := 0
	s.mu.Lock()
	s.screen.budget = 20 * time.Millisecond
	s.screen.term.RegisterCsiHandler(xterm.FunctionIdentifier{Final: 'y'}, func(*xterm.Params) bool {
		calls++
		time.Sleep(30 * time.Millisecond)
		return true
	})
	s.mu.Unlock()

	output := "before\x1b[y" + strings.Repeat(" ", screenWritePiece) + "\x1b[yafter"
	att.writeOutput(t, output)
	att.writeOutput(t, "\r\nlater output")
	waitSnapshot(t, h, run, output+"\r\nlater output")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.screen.term != nil || calls != 1 {
		t.Fatalf("screen on = %t after %d slow calls, want off after 1", s.screen.term != nil, calls)
	}
}

func plainTerminal(t *testing.T, cols, rows int) *xterm.Terminal {
	t.Helper()
	plain := xterm.New(xterm.WithCols(cols), xterm.WithRows(rows), xterm.WithScrollback(snapshotScrollback))
	t.Cleanup(plain.Dispose)
	return plain
}

func sizedScreen(t *testing.T, cols, rows uint) *terminalScreen {
	t.Helper()
	screen, err := newTerminalScreen(cols, rows)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(screen.dispose)
	return screen
}

func requireOn(t *testing.T, screen *terminalScreen) {
	t.Helper()
	if screen.term == nil {
		t.Fatalf("screen is off: %v", screen.offReason)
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

func TestAScreenBoundsHyperlinks(t *testing.T) {
	for _, end := range []string{"\x1b[2J", "\x1b[M", "\x1bc"} {
		screen := sizedScreen(t, 120, 30)
		start := time.Now()
		screen.write([]byte(strings.Repeat("\x1b]8;;a\x07", 40000)))
		requireOn(t, screen)
		if got := len(screen.term.Buffer().Markers); got != 0 {
			t.Fatalf("screen keeps %d line markers, want none", got)
		}
		screen.write([]byte(end + "after"))
		requireOn(t, screen)
		if took := time.Since(start); took > time.Second {
			t.Fatalf("rendering took %s, want under a second", took)
		}
	}

	output := []byte("a \x1b]8;id=1;https://example.com/\x07\x1b[4;32mlink\x1b[0m\x1b]8;;\x07 b")
	screen, plain := sizedScreen(t, 120, 30), plainTerminal(t, 120, 30)
	screen.write(output)
	_, _ = plain.Write(output)
	if got, want := makeScreenSnapshot(screen, modeScanner{}, TerminalPosition{}).Data, xterm.NewSerializeAddon(plain).Serialize(nil); string(got) != "\x1bc"+string(want) {
		t.Fatalf("snapshot = %q, want %q", got, want)
	}
}

func TestAScreenBoundsANarrowingResize(t *testing.T) {
	for _, tc := range []struct{ cols, rows, toCols, toRows uint }{
		{120, 30, 2, 30}, {120, 30, 45, 60}, {120, 30, 7, 10}, {400, 50, 2, 50}, {500, 500, 2, 500},
		{2000, 50, 2, 50}, {4096, 40, 2, 40}, {4096, 40, 2, 4096}, {240, 4096, 4096, 40},
	} {
		t.Run(fmt.Sprintf("%dx%d to %dx%d", tc.cols, tc.rows, tc.toCols, tc.toRows), func(t *testing.T) {
			screen := sizedScreen(t, tc.cols, tc.rows)
			screen.budget = time.Minute
			for range tc.rows + snapshotScrollback {
				screen.write([]byte(strings.Repeat("a", int(tc.cols)) + "\r\n"))
			}
			screen.write([]byte("ok"))
			requireOn(t, screen)
			if got := allocated(func() {
				if err := screen.resize(tc.toCols, tc.toRows); err != nil {
					t.Fatal(err)
				}
			}); got > 256<<20 {
				t.Fatalf("resize allocated %d MiB, want at most 256", got>>20)
			}
			requireOn(t, screen)
			if line := screen.term.GetLine(screen.term.CursorY()); strings.TrimSpace(line) != "ok" {
				t.Fatalf("cursor line = %q, want %q", line, "ok")
			}
			screen.write([]byte("\r\nz"))
			requireOn(t, screen)
			if got := screen.lastLine(); got != "z" {
				t.Fatalf("last line = %q, want z", got)
			}
		})
	}

	for _, y := range []int{1, 12, 24} {
		screen := sizedScreen(t, 93, 24)
		for range 60 {
			screen.write([]byte(strings.Repeat("a", 90) + "\r\n"))
		}
		screen.write(fmt.Appendf(nil, "\x1b[%dH", y))
		if err := screen.resize(15, 43); err != nil {
			t.Fatal(err)
		}
		requireOn(t, screen)
	}

	screen, plain := sizedScreen(t, 120, 30), plainTerminal(t, 120, 30)
	for i := range 40 {
		line := fmt.Appendf(nil, "%d %s 日本\r\n", i, strings.Repeat("word ", i))
		screen.write(line)
		_, _ = plain.Write(line)
	}
	for _, cols := range []int{45, 100, 60, 120} {
		if err := screen.resize(uint(cols), 30); err != nil {
			t.Fatal(err)
		}
		plain.Resize(cols, 30)
		requireOn(t, screen)
		assertEquivalentScreen(t, plain, screen.term)
	}
}

func TestAScreenBoundsCombinedText(t *testing.T) {
	screen := sizedScreen(t, 120, 30)
	row := []byte(strings.Repeat("e"+strings.Repeat("\u0301", 300), 120))
	for range 230 {
		screen.write(row)
	}
	requireOn(t, screen)
	line := screen.term.Buffer().Lines.Get(0)
	if got, want := line.GetString(5), "e"+strings.Repeat("\u0301", maxCombined); got != want {
		t.Fatalf("cell holds %d characters, want %d", utf8.RuneCountInString(got), utf8.RuneCountInString(want))
	}
	if got := len(makeScreenSnapshot(screen, modeScanner{}, TerminalPosition{}).Data); got > 1<<20 {
		t.Fatalf("snapshot is %d bytes, want at most 1 MiB", got)
	}
	screen.write([]byte("\r\n\x1b[31mnext"))
	if got := screen.lastLine(); got != "next" {
		t.Fatalf("last line = %q, want next", got)
	}
}

func TestAScreenBoundsControlStrings(t *testing.T) {
	for _, open := range []string{"\x1b]2;", "\x1bP$q", "\x1b_G", "\x1b^", "\u009d2;"} {
		screen := sizedScreen(t, 120, 30)
		start := time.Now()
		payload := bytes.Repeat([]byte("x"), 32<<10)
		screen.write([]byte("before" + open))
		for range 64 {
			screen.write(payload)
		}
		if took := time.Since(start); took > time.Second {
			t.Fatalf("%q: rendering 2 MiB took %s, want under a second", open, took)
		}
		requireOn(t, screen)
		snapshot := makeScreenSnapshot(screen, modeScanner{}, TerminalPosition{})
		if len(snapshot.Data) > maxSnapshotContinuation {
			t.Fatalf("%q: snapshot is %d bytes", open, len(snapshot.Data))
		}
		rest := []byte("xx\x1b\\ after")
		screen.write(rest)
		restored := restoreScreenSnapshot(t, snapshot)
		_, _ = restored.Write(rest)
		assertEquivalentScreen(t, restored, screen.term)
		if got := screen.lastLine(); got != "before after" {
			t.Fatalf("%q: last line = %q, want %q", open, got, "before after")
		}
	}
}

func TestASnapshotPastItsBudgetIsTheTail(t *testing.T) {
	screen := sizedScreen(t, 120, 30)
	screen.write([]byte("\x1b[31mtext"))
	screen.budget = 0
	for range 2 {
		if got := string(makeScreenSnapshot(screen, modeScanner{}, TerminalPosition{}).Data); got != "\x1bc\x1b[31mtext" {
			t.Fatalf("snapshot = %q, want the output", got)
		}
	}
	if screen.term != nil {
		t.Fatal("screen is on, want off")
	}
}

func TestAScreenHoldsItsBudgetAtEachSequence(t *testing.T) {
	for _, sequence := range []string{"\x1b[ @", "\x1b[ A", "\x1b['}", "\x1b['~", "\x1bc", "\x1b#8", "\x1b[2J", "\x1b[9999999b", "\x1b[?1049h\x1b[?1049l"} {
		screen := sizedScreen(t, 400, 2400)
		screen.write([]byte("x"))
		screen.budget = 10 * time.Millisecond
		start := time.Now()
		screen.write([]byte(strings.Repeat("x"+sequence, 4000)))
		if took := time.Since(start); screen.term != nil || took > 2*time.Second {
			t.Fatalf("%q: screen on = %t after %s, want off within 2s", sequence, screen.term != nil, took)
		}
	}
}

func TestScreenUTF8AcrossPieces(t *testing.T) {
	for _, char := range []string{"\ufffd", "日", "👩"} {
		for before := screenWritePiece - 4; before <= screenWritePiece; before++ {
			output := []byte(strings.Repeat("a", before) + char + "z")
			screen, plain := sizedScreen(t, 120, 200), plainTerminal(t, 120, 200)
			screen.write(output)
			_, _ = plain.Write(output)
			requireOn(t, screen)
			assertEquivalentScreen(t, plain, screen.term)
			if got, want := string(screen.addon.Serialize(nil)), string(xterm.NewSerializeAddon(plain).Serialize(nil)); got != want {
				t.Fatalf("serialized screen = %q, want %q", got, want)
			}
			if line, err := renderLastLine(output, 120, 200); err != nil || line != string(output) {
				t.Fatalf("last line = %q, %v, want %q", line, err, output)
			}
		}
	}
}

func TestScreenTailAtCapacity(t *testing.T) {
	first := recordedOutputs[0].output
	for _, tc := range []struct{ name, output, want string }{
		{"line", first + strings.Repeat("a", 65536) + "\n", "aaa\n"},
		{"character", first + strings.Repeat("a", 32767) + "日" + strings.Repeat("x", 65534), "xxx"},
		{"title", first + "\x1b]0;" + strings.Repeat("x", 65536), "\x1b]x"},
		{"finished title", first + "\x1b]0;" + strings.Repeat("x", 65536) + "\x07text", "text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			screen := sizedScreen(t, 120, 30)
			for _, piece := range [][]byte{[]byte(tc.output[:len(first)]), []byte(tc.output[len(first):])} {
				screen.write(piece)
			}
			if screen.term != nil {
				t.Fatal("screen is on, want off")
			}
			snapshot := makeScreenSnapshot(screen, modeScanner{}, TerminalPosition{Epoch: "e"})
			if !bytes.HasSuffix(snapshot.Data, []byte(tc.want)) || !utf8.Valid(snapshot.Data) {
				t.Fatalf("snapshot ends in %q, valid UTF-8 %t, want %q", snapshot.Data[max(len(snapshot.Data)-20, 0):], utf8.Valid(snapshot.Data), tc.want)
			}
			if len(snapshot.Data) > 2*screenTailBytes {
				t.Fatalf("snapshot is %d bytes", len(snapshot.Data))
			}
			restored, err := restoreCheckpointScreen(screenCheckpoint{Cols: snapshot.Cols, Rows: snapshot.Rows, Data: snapshot.Data})
			if err != nil {
				t.Fatal(err)
			}
			defer restored.screen.dispose()
			restored.screen.write([]byte("\x1b\\end"))
			if restored.screen.term == nil {
				return
			}
			if got := restored.screen.lastLine(); !strings.HasSuffix(got, "end") {
				t.Fatalf("restored last line = %q, want it to end in end", got)
			}
		})
	}
	var tail screenTail
	for range 5 {
		tail.add(bytes.Repeat([]byte("a"), screenTailBytes/2-1))
		tail.add([]byte("日"))
	}
	if got := tail.appendTo(nil); !utf8.Valid(got) || len(got) < screenTailBytes/2 {
		t.Fatalf("tail holds %d bytes, valid UTF-8 %t", len(got), utf8.Valid(got))
	}
}

func TestScreenRuleAfterCombinedLabel(t *testing.T) {
	for _, output := range []string{"e\u0301─\x1b[77b", "日─\x1b[70b", "e\u0301\x1b[60b", "\x1b[79Gx\x1b[5b", "a\x1b[81b", "日\x1b[41b"} {
		screen, plain := sizedScreen(t, 80, 1), plainTerminal(t, 80, 1)
		screen.write([]byte(output))
		_, _ = plain.Write([]byte(output))
		requireOn(t, screen)
		assertEquivalentScreen(t, plain, screen.term)
	}
	screen, plain := sizedScreen(t, 120, 30), plainTerminal(t, 120, 30)
	screen.write([]byte("a\x1b[3601b"))
	_, _ = plain.Write([]byte("a\x1b[3601b"))
	assertEquivalentScreen(t, plain, screen.term)
}

func TestObservationAtSerializationBoundary(t *testing.T) {
	h, key, att := observationSession(t, 1<<10)
	att.writeOutput(t, "text")
	s := h.lookup(key)
	waitFor(t, "the output", func() bool {
		o, err := h.ObserveSession(key)
		return err == nil && o.Lines[0].Text == "text"
	})
	s.mu.Lock()
	s.screen.addon = nil
	s.mu.Unlock()
	o, err := h.ObserveSession(key)
	if !errors.Is(err, ErrSnapshotUnavailable) || o.Lines != nil || o.Cols != 12 || o.Generation != h.SessionGeneration(key) {
		t.Fatalf("ObserveSession = %+v, %v; want geometry and generation with ErrSnapshotUnavailable", o, err)
	}
	wait, err := h.WaitSession(context.Background(), key, WaitRequest{Generation: o.Generation, AfterOutput: &TerminalPosition{Epoch: o.Position.Epoch}, Timeout: time.Second})
	if err != nil || !wait.Matched || wait.Screen.Position != o.Position {
		t.Fatalf("WaitSession for output = %+v, %v; want a match", wait, err)
	}
}

func TestContinuationStopsWhenOff(t *testing.T) {
	screen := sizedScreen(t, 80, 24)
	calls := 0
	screen.continuationParser.RegisterCsiHandler(xterm.FunctionIdentifier{Final: 'y'}, func(params *xterm.Params) bool {
		calls++
		return params.Params[len(params.Params)+calls] == 0
	})
	screen.write([]byte("a\x1b[yb\x1b[yc"))
	if calls != 1 || screen.term != nil {
		t.Fatalf("calls = %d, screen on = %t; want one call and the screen off", calls, screen.term != nil)
	}
	if got := string(screen.tail.appendTo(nil)); !strings.HasSuffix(got, "b\x1b[yc") {
		t.Fatalf("tail = %q, want the later output", got)
	}
}

func TestDevelopmentTerminalAnswerPosition(t *testing.T) {
	h, err := New(Config{TranscriptDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	att := &answeringAtt{fakeAtt: newFakeAtt()}
	t.Cleanup(func() { _ = att.inR.Close(); _ = att.inW.Close(); _ = att.outW.Close() })
	key := RunShellSession("answer-position", "t1")
	if err := h.StartDevelopmentSession(context.Background(), key, att, 120, 30); err != nil {
		t.Fatal(err)
	}
	att.writeOutput(t, "ready\r\n")
	waitFor(t, "the answered position", func() bool { return att.answered.Load() == 7 })
	output := recordedOutputs[0].output + "\r\n\x1b[6n"
	att.writeOutput(t, output)
	waitFor(t, "the output", func() bool {
		o, err := h.ReadSessionOutput(key, OutputRequest{})
		return err == nil && o.Position.Sequence == TerminalSequence(7+len(output))
	})
	if _, err := h.ObserveSession(key); !errors.Is(err, ErrSnapshotUnavailable) {
		t.Fatalf("ObserveSession = %v, want ErrSnapshotUnavailable", err)
	}
	if got := att.answered.Load(); got != 7 {
		t.Fatalf("answered position = %d, want 7", got)
	}
}
