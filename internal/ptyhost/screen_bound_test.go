package ptyhost

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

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
		{"x\x1b[%db", cols * rows},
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
		"\x1b]8;;https://example.com/" + strings.Repeat("p", 3*screenWritePiece) + "\x07link\x1b]8;;\x07",
		strings.Repeat("\x1b[32mword 日本 \x1b[0m", screenWritePiece/4),
	} {
		screen := numberedScreen(t)
		plain := xterm.New(xterm.WithCols(40), xterm.WithRows(10), xterm.WithScrollback(snapshotScrollback))
		t.Cleanup(plain.Dispose)
		_, _ = plain.Write(screen.tail.bytes())
		_, _ = plain.Write([]byte(output))
		screen.write([]byte(output))
		if screen.term == nil {
			t.Fatalf("screen is off after %.40q: %v", output, screen.offReason)
		}
		assertEquivalentScreen(t, plain, screen.term)
	}
}

func TestAScreenBoundsARepeatOfACombinedCharacter(t *testing.T) {
	screen := numberedScreen(t)
	screen.write([]byte("\x1b[H\x1b[2Je" + strings.Repeat("\u0301", 150) + "\x1b[10000000b"))
	if screen.term == nil {
		t.Fatalf("screen is off: %v", screen.offReason)
	}
	if got := screen.term.CursorX(); got != 1+2 {
		t.Fatalf("cursor column = %d, want 3", got)
	}
	screen.write([]byte("\x1b[H\x1b[2Je" + strings.Repeat("\u0301", 500) + "\x1b[10000000b"))
	if screen.term == nil {
		t.Fatalf("screen is off: %v", screen.offReason)
	}
	if got := screen.term.CursorX(); got != 1 {
		t.Fatalf("cursor column = %d, want 1", got)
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
