package ptyhost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand"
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
		{"narrower on a long line", []step{write(strings.Repeat("a", 9000)), resize(40, 30), write("b"), resize(120, 30)}},
		{"narrower with full lines", []step{write(strings.Repeat(strings.Repeat("a", 120)+"\r\n", 60) + "END"), resize(40, 30), resize(200, 30), resize(77, 12), write("end")}},
		{"narrower with wide lines", []step{write(strings.Repeat(strings.Repeat("日", 85)+"\r\n", 40) + "END"), resize(81, 30), resize(33, 40), resize(150, 20)}},
		{"narrower with rows added", []step{resize(1000, 20), write(strings.Repeat("a", 1000) + "\r\n" + strings.Repeat("b", 1000) + "\r\nEND"), resize(240, 300), resize(80, 24)}},
		{"narrower with the cursor above", []step{write(log.String() + "\x1b[4;7H"), resize(60, 30), write("x"), resize(130, 45)}},
		{"narrower alternate screen", []step{write(log.String() + "\x1b[?1049h\x1b[2;8r\x1b[5;5Hprogram"), resize(70, 25), write("\x1b[Hredraw\x1b[K"), write("\x1b[?1049lshell")}},
		{"program redraw", []step{write("\x1b[?1049h\x1b[?25l\x1b[H\x1b[2J┌\x1b(0q\x1b[117b\x1b(B┐\r\n"), write(strings.Repeat("\x1b[H\x1b[2;2H\x1b[7mstatus\x1b[0m \x1b[100b\x1b[3;29r\x1b[29;1H\n\x1b[r\x1b[L\x1b[P\x1b[2@", 20)), write("\x1b[?25h\x1b[?1049l$ ")}},
		{"emoji", []step{write("👨\u200d👩\u200d👧\u200d👦 👩🏽\u200d❤\ufe0f\u200d💋\u200d👨🏻 👍🏿 🇫🇷🇯🇵 1\ufe0f\u20e3 #\ufe0f\u20e3 ☺\ufe0e ❤\ufe0f 🏴\U000e0067\U000e0062\U000e0065\U000e006e\U000e0067\U000e007f end")}},
		{"clusters", []step{write("नमस्ते क्षत्रिय स्त्री தமிழ் നമസ്കാരം বাংলা"), write("\r\nที่นี่ น้ำ กำลัง ผู้ใหญ่\r\nខ្មែរ မြန်မာ བོད་ 한국어")}},
		{"marks after a string terminator", []step{write("e" + strings.Repeat("\u0301", 16)), write("\u009c" + strings.Repeat("\u0301", 16)), write("\x1b^message\u009c\u0323x")}},
		{"marks after a resize", []step{resize(80, 24), write("e" + strings.Repeat("\u0301", 16) + "A"), resize(2, 24), write(strings.Repeat("\u0301", 16))}},
		{"marks at the last column", []step{write("\x1b[?7l\x1b[118G日" + strings.Repeat("\u0301", 8)), write(strings.Repeat("\x1b[120G日\u0301", 3) + "\x1b[3b"), write("\x1b[?7hz")}},
		{"a cell with many marks", []step{write("a" + strings.Repeat("\u0301", 500) + "b"), write("c\u0301\x1b[5b")}},
		{"links without attributes", []step{write("a \x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\ b"), write("\x1b[32m\x1b]8;id=x:a=b;https://example.com\x07green\x1b[0m\x1b]8;;\x07 \x1b]8;;broken")}},
		{"links with underlines", []step{write("\x1b[4m\x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\ \x1b[4:3;58;5;9mcurl\x1b[24m"), write("\x1b]8;;https://example.com/a\x07over\r\ntwo lines\x1b]8;;\x07")}},
		{"links of mixed underlines", []step{write(strings.Repeat("\x1b]8;;https://example.com/a\x07\x1b[4ma\x1b]8;;\x07\x1b]8;;https://example.com/b\x07\x1b[4:3mb\x1b]8;;\x07\x1b[24m\x1b]8;;https://example.com/c\x07c\x1b]8;;\x07", 700))}},
		{"a list of links", []step{write(strings.Repeat("\x1b]8;;file:///srv/name\x07name\x1b]8;;\x07  ", 3000)), write("\x1b[3Mend")}},
		{"repeats in a row", []step{write("─\x1b[77b\r\n─\x1b[119b"), write("\r\nlabel e\u0301\x1b[5b 日\x1b[58b"), write("\r\n\x1b[1;4:3;38;2;250;10;30;44m═\x1b[90b\x1b[0m. ")}},
		{"repeats past a row", []step{write("─\x1b[120b\r\n日\x1b[60b"), write("\x1b[100Ge\u0301\x1b[300b\x1b[3b"), write("x\x1b[0m\x1b[3b\u0301y\x1b[0b")}},
		{"repeats past the screen", []step{write("x\x1b[3600b"), write("日\u0301\x1b[1830b"), write("\x1b[31me\x1b[7300b")}},
		{"repeats past the scrollback", []step{write(log.String() + "\x1b[H\x1b[42mx\x1b[0m"), write("e\u0301\x1b[27601b."), write("日\x1b[33333b.")}},
		{"repeats on a small screen", []step{resize(40, 2), write("e\x1b[200b"), write("\r\ne\u0301\x1b[9000b")}},
		{"repeats without wrapping", []step{write("\x1b[?7lx\x1b[200b\r\n日\x1b[200b\r\ne\u0301\x1b[300bz"), write("\r\n日\u0301\x1b[80b")}},
		{"repeats in insert mode", []step{write("abcdef 日本\r\x1b[4hx\x1b[3b\u0301日\x1b[200b"), write("\x1b[H\x1b[45me\u0301\x1b[30000b"), write("\x1b[4lend")}},
		{"many redraws", []step{write(strings.Repeat("\x1b[?1049h\x1b[H\x1b[2J─\x1b[119b\x1b[5M\x1b[?1049l", 100))}},
		{"progress at 120x30", []step{write("\x1b[30H"), write(strings.Repeat("\r42%\x1b[J", 148471))}},
		{"progress at 240x80", []step{resize(240, 80), write("\x1b[80H"), write(strings.Repeat("\r42%\x1b[J", 15421))}},
		{"progress at 500x150", []step{resize(500, 150), write("\x1b[150H"), write(strings.Repeat("\r42%\x1b[J", 3667))}},
		{"progress at 240x4096", []step{resize(240, 4096), write("\x1b[4096H"), write(strings.Repeat("\r42%\x1b[J", 274))}},
		{"a wide combined repeat without wrapping", []step{resize(2, 9), write("\x1b[?7lか\u3099\x1b[220b")}},
		{"insert mode on a narrowed alternate screen", []step{resize(600, 10), write("\x1b[?1049h\x1b[?7l\x1b[4h"), resize(2, 10), write("x\x1b[500b"), resize(600, 10)}},
		{"insert mode rows at 500 columns", []step{resize(500, 30), write("text\x1b[4h" + strings.Repeat("\x1b[Hx\x1b[499b\r\nx\x1b[499b", 15))}},
		{"insert mode rows at 4096 columns", []step{resize(4096, 40), write("\x1b[4hx\x1b[4095b\r\nx\x1b[4095b")}},
		{"an insert mode repeat over rows", []step{resize(1000, 40), write("\x1b[4hx\x1b[12287b")}},
		{"a wide character's repeat after a resize", []step{resize(8, 4), write("abc\x1b[7G日"), resize(5, 4), write("\x1b["), write("20b")}},
		{"a repeat beside a cell of marks after a resize", []step{resize(40, 10), write("\x1b[40Ge"), resize(39, 10), write(strings.Repeat("\u0301", 171) + "x"), resize(40, 10), write("\x1b[90b")}},
		{"repeats in a region", []step{write("\x1b[3;9r\x1b[9Hx\x1b[2000b"), write("\x1b[20Hy\x1b[1500b")}},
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
				requireSame(t, screen, plain)
			}
		})
	}
}

func TestAScreenRendersALongWriteAsItsReads(t *testing.T) {
	var log strings.Builder
	for i := 0; log.Len() < 1<<20; i++ {
		fmt.Fprintf(&log, "\x1b[3%dm%d\x1b[0m %s日本 e\u0301 👩\u200d👧\ufffd\r\n", i%8, i, strings.Repeat("word ", i%30))
	}
	outputs := map[string]string{
		"log":   log.String(),
		"title": "a\x1b]2;" + strings.Repeat("title 日", 50000) + "\x07b\x1b]2;" + strings.Repeat("t", 200000),
	}
	for _, char := range []string{"\ufffd", "é", "日", "👩", "e\u0301", "\x1b[31m"} {
		for before := range 4 {
			outputs[fmt.Sprintf("%q after %d", char, before)] = strings.Repeat("a", before) + strings.Repeat(char, 100000/len(char))
		}
	}
	for name, output := range outputs {
		t.Run(name, func(t *testing.T) {
			screen, plain := sizedScreen(t, 120, 30), plainTerminal(t, 120, 30)
			screen.write([]byte(output))
			reads := output
			for len(reads) > 0 {
				n := min(len(reads), 32<<10)
				for n < len(reads) && !utf8.RuneStart(reads[n]) {
					n--
				}
				_, _ = plain.Write([]byte(reads[:n]))
				reads = reads[n:]
			}
			requireSame(t, screen, plain)
			whole := plainTerminal(t, 120, 30)
			_, _ = whole.Write([]byte(output))
			requireSame(t, screen, whole)
		})
	}
}

func TestAScreenRendersGeneratedOutputAsTheLibraryDoes(t *testing.T) {
	rng := rand.New(rand.NewSource(704))
	compared := 0
	for range 30 {
		cols, rows := 2+rng.Intn(150), 1+rng.Intn(40)
		screen, plain := sizedScreen(t, uint(cols), uint(rows)), plainTerminal(t, cols, rows)
		library := func(call func()) (done bool) {
			defer func() { done = recover() == nil }()
			call()
			return
		}
		for range 12 {
			var done bool
			output := ""
			if rng.Intn(4) == 0 {
				cols, rows = 2+rng.Intn(150), 1+rng.Intn(40)
				output = fmt.Sprintf("resize to %dx%d", cols, rows)
				done = library(func() { plain.Resize(cols, rows) })
				if err := screen.resize(uint(cols), uint(rows)); err != nil {
					t.Fatal(err)
				}
			} else {
				output = generatedOutput(rng, cols, []int{1, 5, 60, 130, 300, 5000})
				done = library(func() { _, _ = plain.Write([]byte(output)) })
				screen.write([]byte(output))
			}
			if done != (screen.term != nil) {
				t.Fatalf("after %.300q the screen is on = %t, want %t: %v", output, screen.term != nil, done, screen.offReason)
			}
			if !done || longestCell(plain) > maxCellText {
				break
			}
			compared++
			requireSame(t, screen, plain)
		}
	}
	if compared < 200 {
		t.Fatalf("compared %d steps, want at least 200", compared)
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
			restored, err := restoreCheckpointScreen(screenCheckpoint{Cols: snapshot.Cols, Rows: snapshot.Rows, Data: snapshot.Data})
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
