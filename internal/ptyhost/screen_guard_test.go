package ptyhost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

var recordedOutputs = []struct {
	name   string
	cols   uint
	output string
}{
	{"output 1", 120, strings.Repeat("a", 120) + "\x1b[0m\u0301"},
	{"output 2", 120, strings.Repeat("a", 120) + "\x1b[0m\ufe0f"},
	{"output 3", 120, strings.Repeat("a", 120) + "\x1b[0m\u200d"},
	{"output 4", 80, strings.Repeat("a", 80) + "\x1b[0m\u0301"},
	{"output 5", 80, strings.Repeat("a", 80) + "\x1b[0m\ufe0f"},
	{"output 6", 80, strings.Repeat("a", 80) + "\x1b[0m\u200d"},
	{"output 7", 120, "\x1b[120G\x1b[0mX\x1b[0m\u0301"},
}

func recordedOutput(t *testing.T, h *Host, run domain.RunID) string {
	t.Helper()
	window, err := h.Replay(run)
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	defer func() { _ = window.Reader.Close() }()
	data, err := io.ReadAll(window.Reader)
	if err != nil {
		t.Fatalf("read replay: %v", err)
	}
	return string(data)
}

func waitSnapshot(t *testing.T, h *Host, run domain.RunID, text string) ScreenSnapshot {
	t.Helper()
	var snapshot ScreenSnapshot
	waitFor(t, fmt.Sprintf("the output in the snapshot of %s", run), func() bool {
		var err error
		snapshot, err = h.Snapshot(run)
		return err == nil && bytes.Contains(snapshot.Data, []byte(text))
	})
	return snapshot
}

func TestASessionKeepsItsOutputWithTheScreenOff(t *testing.T) {
	for _, tc := range recordedOutputs {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newTestHost(t, func(cfg *Config) { cfg.DefaultCols = tc.cols })
			run, other := domain.RunID("run-one"), domain.RunID("run-two")
			att, otherAtt := newFakeAtt(), newFakeAtt()
			if err := h.StartSession(context.Background(), RunSession(run), att); err != nil {
				t.Fatal(err)
			}
			if err := h.StartSession(context.Background(), RunSession(other), otherAtt); err != nil {
				t.Fatal(err)
			}
			viewer := startAttach(t, h, run, "m1", tc.cols, 30, true)
			waitAttached(t, h, run, 1)

			att.writeOutput(t, tc.output)
			att.writeOutput(t, "\r\nlater output")
			otherAtt.writeOutput(t, "\x1b[2;3Hother screen")

			waitFor(t, "the viewer's output", func() bool {
				return strings.HasSuffix(viewer.out.String(), tc.output+"\r\nlater output")
			})
			snapshot := waitSnapshot(t, h, run, tc.output+"\r\nlater output")
			if snapshot.Cols != tc.cols || snapshot.Rows != 30 {
				t.Fatalf("snapshot geometry = %dx%d, want %dx30", snapshot.Cols, snapshot.Rows, tc.cols)
			}
			if got, want := snapshot.Position.Sequence, TerminalSequence(len(tc.output)+len("\r\nlater output")); got != want {
				t.Fatalf("snapshot position = %d, want %d", got, want)
			}
			if _, err := h.ObserveSession(RunSession(run)); !errors.Is(err, ErrSnapshotUnavailable) {
				t.Fatalf("ObserveSession = %v, want ErrSnapshotUnavailable", err)
			}
			if _, err := h.WaitSession(context.Background(), RunSession(run), WaitRequest{
				Generation: h.SessionGeneration(RunSession(run)), Contains: "later", Timeout: MaxWait,
			}); !errors.Is(err, ErrSnapshotUnavailable) {
				t.Fatalf("WaitSession = %v, want ErrSnapshotUnavailable", err)
			}
			waitFor(t, "the other session's screen", func() bool {
				o, err := h.ObserveSession(RunSession(other))
				return err == nil && o.Lines[1].Text == "  other screen"
			})

			_ = att.outW.Close()
			line, err := h.LastLine(context.Background(), run, 5*time.Second)
			if err != nil || line != "later output" {
				t.Fatalf("LastLine = %q, %v, want %q", line, err, "later output")
			}
			if got := recordedOutput(t, h, run); got != tc.output+"\r\nlater output" {
				t.Fatalf("transcript = %q, want every byte of the output", got)
			}
		})
	}
}

func TestRecordedLastLine(t *testing.T) {
	for _, tc := range recordedOutputs {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newTestHost(t, func(cfg *Config) { cfg.DefaultCols = tc.cols })
			run := domain.RunID("run-last-line")
			att := newFakeAtt()
			if err := h.StartSession(context.Background(), RunSession(run), att); err != nil {
				t.Fatal(err)
			}
			att.writeOutput(t, "working\r\n\x1b]0;title\x07\x1b[31m"+tc.output+"\r\n\x1b[0m\r\n")
			_ = att.outW.Close()

			mark := tc.output[strings.LastIndex(tc.output, "m")+1:]
			want := strings.Repeat("a", strings.Count(tc.output, "a")) + strings.Repeat("X", strings.Count(tc.output, "X")) + mark
			got, err := h.LastLine(context.Background(), run, 5*time.Second)
			if err != nil || got != want {
				t.Fatalf("LastLine = %q, %v, want %q", got, err, want)
			}
		})
	}
}

func startStored(t *testing.T, h *Host, key SessionKey) *fakeAtt {
	t.Helper()
	att := newFakeAtt()
	waitFor(t, "the session to start over its stored output", func() bool {
		err := h.StartSession(context.Background(), key, att)
		if err != nil && !errors.Is(err, ErrSnapshotPending) {
			t.Fatalf("StartSession: %v", err)
		}
		return err == nil
	})
	return att
}

func TestStoredSessionStart(t *testing.T) {
	const cols, rows = 120, 30
	output := recordedOutputs[0].output
	store := func(t *testing.T, path, before, after string, snap func(TerminalPosition) ScreenSnapshot) {
		t.Helper()
		tr, err := newCastWriter(path, cols, rows)
		if err != nil {
			t.Fatal(err)
		}
		tr.output([]byte(before))
		if snap != nil {
			capture, err := tr.captureCheckpoint(checkpointPath(path), snap(TerminalPosition{Epoch: "stored", Sequence: TerminalSequence(len(before))}))
			if err != nil {
				t.Fatal(err)
			}
			if err := capture.persist(); err != nil {
				t.Fatal(err)
			}
		}
		tr.output([]byte(after))
		if err := tr.close(); err != nil {
			t.Fatal(err)
		}
	}
	raw := func(data string) func(TerminalPosition) ScreenSnapshot {
		return func(position TerminalPosition) ScreenSnapshot {
			return ScreenSnapshot{Cols: cols, Rows: rows, Data: []byte("\x1bc" + data), Position: position}
		}
	}
	for _, tc := range []struct {
		name          string
		before, after string
		snap          func(TerminalPosition) ScreenSnapshot
	}{
		{"transcript", "first\r\n" + output, "", nil},
		{"checkpoint", "first\r\n" + output, "", raw("first\r\n" + output)},
		{"transcript after a checkpoint", "first\r\n", output, raw("first\r\n")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, dir := newTestHost(t)
			run := domain.RunID("run-stored")
			store(t, filepath.Join(dir, string(run)+".cast"), tc.before, tc.after, tc.snap)
			waitSnapshot(t, h, run, output)

			att := startStored(t, h, RunSession(run))
			att.writeOutput(t, "\r\nafter start")
			waitSnapshot(t, h, run, output+"\r\nafter start")
			if err := h.StopSession(context.Background(), RunSession(run)); err != nil {
				t.Fatal(err)
			}
			if got, want := recordedOutput(t, h, run), "first\r\n"+output+"\r\nafter start"; got != want {
				t.Fatalf("transcript = %q, want %q", got, want)
			}
		})
	}
	t.Run("member terminal", func(t *testing.T) {
		h, _ := newTestHost(t)
		key := TerminalSession("m1", "main")
		store(t, h.transcriptPath(key), output, "", nil)
		att := startStored(t, h, key)
		att.writeOutput(t, "\r\nafter start")
		waitFor(t, "output after the start", func() bool {
			snapshot, err := h.lookup(key).snapshot()
			return err == nil && bytes.HasSuffix(snapshot.Data, []byte(output+"\r\nafter start"))
		})
	})
}

func TestAnOffScreenKeepsItsSize(t *testing.T) {
	screen, err := newTerminalScreen(120, 30)
	if err != nil {
		t.Fatal(err)
	}
	screen.write([]byte("\x1b[?2004h" + recordedOutputs[0].output))
	if err := screen.resize(80, 24); err != nil {
		t.Fatal(err)
	}
	if err := screen.resize(maxScreenCols+1, 24); !errors.Is(err, errScreenDimensions) {
		t.Fatalf("resize = %v, want errScreenDimensions", err)
	}
	screen.write([]byte("\r\nafter"))
	snapshot := makeScreenSnapshot(screen, modeScanner{set: map[int]bool{2004: true}}, TerminalPosition{})
	if snapshot.Cols != 80 || snapshot.Rows != 24 {
		t.Fatalf("snapshot geometry = %dx%d, want 80x24", snapshot.Cols, snapshot.Rows)
	}
	if want := "\x1bc\x1b[?2004h\x1b[?2004h" + recordedOutputs[0].output + "\r\nafter"; string(snapshot.Data) != want {
		t.Fatalf("snapshot = %q, want %q", snapshot.Data, want)
	}
	screen.dispose()
	screen.write([]byte("disposed"))
	if snapshot := makeScreenSnapshot(screen, modeScanner{}, TerminalPosition{}); snapshot.Data != nil {
		t.Fatalf("disposed screen's snapshot = %q, want none", snapshot.Data)
	}
}

func generatedOutput(rng *rand.Rand, cols int, counts []int) string {
	marks := []string{"\u0301", "\ufe0f", "\u200d", "\u200b", "\u0e33"}
	long := []string{"\x1b]2;" + strings.Repeat("t", 3000) + "\x07", strings.Repeat("\x1b]8;;a\x07", 50) + "\x1b[2J", "e" + strings.Repeat("\u0301", 30) + "\x1b[99b", "\x1bc", "\ufffd"}
	wide := []string{"日", "👩", "🇫🇷", "한"}
	var b strings.Builder
	for range 1 + rng.Intn(12) {
		switch rng.Intn(11) {
		case 10:
			b.WriteString([]string{"", "\x1b[?7l", "\x1b[?7h", "\x1b[4h", "\x1b[4l"}[rng.Intn(5)])
			fmt.Fprintf(&b, "\x1b[%dG%s%s", cols-rng.Intn(4), append(wide, "e")[rng.Intn(5)], strings.Repeat("\u0301", rng.Intn(20)))
			fmt.Fprintf(&b, "\x1b[%d%c", counts[rng.Intn(len(counts))], "bbbLMST"[rng.Intn(7)])
		case 9:
			fmt.Fprintf(&b, "\x1b]8;;https://example.com/%d\x1b\\\x1b[%dmlink", rng.Intn(9), []int{0, 4, 24, 32}[rng.Intn(4)])
			b.WriteString([]string{"", "\x1b]8;;\x1b\\"}[rng.Intn(2)])
		case 0:
			b.WriteString(strings.Repeat("a", rng.Intn(2*cols)))
		case 1:
			b.WriteString(marks[rng.Intn(len(marks))])
		case 2:
			b.WriteString(wide[rng.Intn(len(wide))])
		case 3:
			fmt.Fprintf(&b, "\x1b[%dG", cols-rng.Intn(3))
		case 4:
			fmt.Fprintf(&b, "\x1b[%d;%d%c", rng.Intn(3*cols), rng.Intn(3*cols), rune('@'+rng.Intn('~'-'@')))
		case 5:
			modes := []int{4, 6, 7, 25, 47, 1047, 1049}
			fmt.Fprintf(&b, "\x1b[%s%d%c", []string{"", "?"}[rng.Intn(2)], modes[rng.Intn(len(modes))], "hl"[rng.Intn(2)])
		case 6:
			b.WriteString([]string{"\r", "\n", "\b", "\t", "\x1b[0m", "\x1bM", "\x1b7", "\x1b8", "\x1b#8"}[rng.Intn(9)])
		case 8:
			b.WriteString(long[rng.Intn(len(long))])
		case 7:
			for range rng.Intn(8) {
				b.WriteByte(byte(rng.Intn(256)))
			}
		}
	}
	return b.String()
}

func TestAScreenTakesGeneratedOutput(t *testing.T) {
	h, _ := newTestHost(t)
	rng := rand.New(rand.NewSource(704))
	for i := range 15 {
		run := domain.RunID(fmt.Sprintf("run-generated-%d", i))
		att := newFakeAtt()
		if err := h.StartSession(context.Background(), RunSession(run), att); err != nil {
			t.Fatal(err)
		}
		s := h.lookup(RunSession(run))
		cols := defaultCols
		var written strings.Builder
		for range 12 {
			output := generatedOutput(rng, cols, []int{1, 2, 5, 20, 60, 120, 300, 9999999})
			written.WriteString(output)
			if output != "" {
				att.writeOutput(t, output)
			}
			waitFor(t, "the output to be taken", func() bool {
				s.mu.Lock()
				defer s.mu.Unlock()
				return s.currentPositionLocked().Sequence == TerminalSequence(written.Len())
			})
			if _, err := h.Snapshot(run); err != nil {
				t.Fatal(err)
			}
			if _, err := h.ObserveSession(RunSession(run)); err != nil && !errors.Is(err, ErrSnapshotUnavailable) {
				t.Fatal(err)
			}
			if rng.Intn(4) == 0 {
				cols = 2 + rng.Intn(150)
				s.mu.Lock()
				err := s.screen.resize(uint(cols), uint(1+rng.Intn(40)))
				s.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := h.StopSession(context.Background(), RunSession(run)); err != nil {
			t.Fatal(err)
		}
		if _, err := h.LastLine(context.Background(), run, 0); err != nil {
			t.Fatal(err)
		}
		if got := recordedOutput(t, h, run); got != written.String() {
			t.Fatalf("transcript %d = %q, want %q", i, got, written.String())
		}
	}
}
