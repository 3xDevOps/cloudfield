package ptyhost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	xterm "github.com/gitpod-io/xterm-go"
)

func sizedScreen(t *testing.T, cols, rows uint) *terminalScreen {
	t.Helper()
	screen, err := newTerminalScreen(cols, rows)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(screen.dispose)
	return screen
}

func TestAScreenRendersAsTheLibraryDoes(t *testing.T) {
	type step struct {
		output     string
		cols, rows uint
	}
	write := func(output string) step { return step{output: output} }
	resize := func(cols, rows uint) step { return step{cols: cols, rows: rows} }
	var log strings.Builder
	for i := range 60 {
		fmt.Fprintf(&log, "\x1b[3%dm%d\x1b[0m %s日本\r\n", i%8, i, strings.Repeat("word ", i))
	}
	for _, tc := range []struct {
		name  string
		steps []step
	}{
		{"text", []step{write("first\r\nsecond\ttab\r\n"), write("10%\r99%")}},
		{"color", []step{write("\x1b[1;4:3;38;2;250;10;30;48;5;17mstyled\x1b[0m plain \x1b[7minverse"), write("\x1b[31mred\x1b[K")}},
		{"alternate screen", []step{write("shell\r\n\x1b[?1049h\x1b[2J\x1b[3;9r\x1b[4;5Hprogram"), write("\x1b[?1049lshell again")}},
		{"scrolling region", []step{write("\x1b[3;9r\x1b[?6h\x1b[2;4Hregion\x1b[3L\x1b[2M\x1b[S\x1b[T")}},
		{"wide characters", []step{write(strings.Repeat("日本한", 50)), write("👩 end")}},
		{"combined characters", []step{write("e\u0301\u0323 👨\u200d👩\u200d👧\u200d👦 a\u00ad\u0301 b" + strings.Repeat("\u0301", 33))}},
		{"links", []step{write("a \x1b]8;id=1;https://example.com/\x07link\x1b]8;;\x07 b"), write("\x1b]8;;https://example.com/\x1b\\\x1b[4mlink\x1b]8;;\x1b\\")}},
		{"titles", []step{write("\x1b]0;title\x07text\x1b]2;" + strings.Repeat("t", 200<<10)), write("end\x1b\\ after")}},
		{"counts", []step{write("a\x1b[3601bz\x1b[99I"), write("\x1b[5;1H\x1b[99Me\u0301─\x1b[77b")}},
		{"replacement character", []step{write(strings.Repeat("a", 1023) + "\ufffdz"), write("\xff\xe6\x97"), write("\xa5 split")}},
		{"narrower and wider", []step{write(log.String()), resize(80, 30), write("more\r\n"), resize(100, 40), resize(120, 30), write("end")}},
		{"narrower with a long line", []step{write(strings.Repeat("a", 9000) + "\r\nEND"), resize(40, 30), write("\r\nmore"), resize(120, 30)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			screen := sizedScreen(t, 120, 30)
			plain := xterm.New(xterm.WithCols(120), xterm.WithRows(30), xterm.WithScrollback(snapshotScrollback))
			t.Cleanup(plain.Dispose)
			addon := xterm.NewSerializeAddon(plain)
			for i, step := range tc.steps {
				if step.cols != 0 {
					if err := screen.resize(step.cols, step.rows); err != nil {
						t.Fatal(err)
					}
					plain.Resize(int(step.cols), int(step.rows))
				} else {
					screen.write([]byte(step.output))
					_, _ = plain.Write([]byte(step.output))
				}
				if screen.term == nil {
					t.Fatalf("step %d: screen is off: %v", i, screen.offReason)
				}
				if got, want := screen.addon.Serialize(nil), addon.Serialize(nil); !bytes.Equal(got, want) {
					t.Fatalf("step %d: serialized screen = %.200q, want %.200q", i, got, want)
				}
				if screen.term.CursorX() != plain.CursorX() || screen.term.CursorY() != plain.CursorY() {
					t.Fatalf("step %d: cursor = %d,%d, want %d,%d", i, screen.term.CursorX(), screen.term.CursorY(), plain.CursorX(), plain.CursorY())
				}
			}
		})
	}
}

func TestAnOffScreenSuppliesItsTail(t *testing.T) {
	first := recordedOutputs[0].output
	for _, tc := range []struct{ name, output, want string }{
		{"line", strings.Repeat("a", 65536) + "\n", "aaa\n"},
		{"character", strings.Repeat("a", 32767) + "日" + strings.Repeat("x", 65534), "xxx"},
		{"unfinished title", "\x1b]0;" + strings.Repeat("x", 65536), "\x1b]0;" + strings.Repeat("x", 65536)},
		{"finished title", "\x1b]0;" + strings.Repeat("x", 65536) + "\x07text", "text"},
		{"many sequences", strings.Repeat("\x1b[31mred\x1b[0m ", 10000), "\x1b[31mred\x1b[0m "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			screen := sizedScreen(t, 120, 30)
			screen.write([]byte(first))
			screen.write([]byte(tc.output))
			if screen.term != nil {
				t.Fatal("screen is on, want off")
			}
			snapshot := makeScreenSnapshot(screen, modeScanner{}, TerminalPosition{Epoch: "e"})
			if !bytes.HasSuffix(snapshot.Data, []byte(tc.want)) || !utf8.Valid(snapshot.Data) {
				t.Fatalf("snapshot ends in %q, valid UTF-8 %t", snapshot.Data[max(len(snapshot.Data)-20, 0):], utf8.Valid(snapshot.Data))
			}
			tail := screen.tail.appendTo(nil)
			if len(tail) > 4*screenTailPart {
				t.Fatalf("tail holds %d bytes, want at most %d", len(tail), 4*screenTailPart)
			}
			for _, inside := range []string{"[31m", "31m", "1m", "m", "[0m", "0m"} {
				if bytes.HasPrefix(tail, []byte(inside)) {
					t.Fatalf("tail begins with %q, inside a sequence", inside)
				}
			}
			restored, err := restoreCheckpointScreen("run.cast", screenCheckpoint{Cols: snapshot.Cols, Rows: snapshot.Rows, Data: snapshot.Data})
			if err != nil {
				t.Fatal(err)
			}
			defer restored.screen.dispose()
			restored.screen.write([]byte("\x1b\\end"))
			again := makeScreenSnapshot(restored.screen, restored.modes, TerminalPosition{Epoch: "e"})
			if !bytes.HasSuffix(again.Data, []byte("end")) {
				t.Fatalf("restored snapshot ends in %q, want end", again.Data[max(len(again.Data)-20, 0):])
			}
		})
	}
}

func TestRenderingStopsOnceOff(t *testing.T) {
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
	if got := string(screen.tail.appendTo(nil)); got != "a\x1b[yb\x1b[yc" {
		t.Fatalf("tail = %q, want the whole output", got)
	}
}

func TestAnObservationWithoutASnapshotHasNoScreen(t *testing.T) {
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
