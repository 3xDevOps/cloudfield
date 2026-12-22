package ptyhost

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type failedSession struct {
	key        SessionKey
	generation uint64
	err        error
}

const (
	failingRun domain.RunID = "run-failing"
	otherRun   domain.RunID = "run-other"
)

func captureLog(t *testing.T) *sink {
	t.Helper()
	out := &sink{}
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(out, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	return out
}

func startRun(t *testing.T, h *Host, run domain.RunID) *fakeAtt {
	t.Helper()
	att := newFakeAtt()
	if err := h.StartSession(context.Background(), RunSession(run), att); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	return att
}

// expectFailed waits until failingRun's session ended with a failure that
// says want, and checks that calls on it return and that otherRun's session
// still handles output.
func expectFailed(t *testing.T, h *Host, failed <-chan failedSession, log *sink, other *fakeAtt, want string) {
	t.Helper()
	got := <-failed
	if got.key != RunSession(failingRun) || !strings.Contains(got.err.Error(), want) {
		t.Fatalf("failed = %s: %v, want %s: %s", got.key, got.err, failingRun, want)
	}
	if current := h.SessionGeneration(got.key); got.generation != current {
		t.Errorf("failed generation = %d, want %d", got.generation, current)
	}
	if active := h.ActiveSessions(string(RunSession(failingRun))); len(active) != 0 {
		t.Errorf("active sessions = %v, want none", active)
	}
	_, _ = h.Snapshot(failingRun)
	if _, _, _, err := h.SessionGeometry(RunSession(failingRun)); err != nil {
		t.Errorf("SessionGeometry: %v", err)
	}
	if err := h.Inject(context.Background(), RunSession(failingRun), "Ada", "", "hello", "\r"); !errors.Is(err, ErrSessionEnded) {
		t.Errorf("Inject = %v, want %v", err, ErrSessionEnded)
	}
	other.writeOutput(t, "still here")
	waitSnapshot(t, h, otherRun, "still here")
	for _, text := range []string{"level=ERROR", "id=" + string(RunSession(failingRun)), want, "goroutine "} {
		if !strings.Contains(log.String(), text) {
			t.Errorf("log lacks %q:\n%s", text, log)
		}
	}
}

func failureHost(t *testing.T, opts ...func(*Config)) (*Host, <-chan failedSession, *sink) {
	t.Helper()
	log := captureLog(t)
	failed := make(chan failedSession, 2)
	h, _ := newTestHost(t, append(opts, func(cfg *Config) {
		cfg.OnFailed = func(key SessionKey, generation uint64, err error) {
			failed <- failedSession{key, generation, err}
		}
	})...)
	return h, failed, log
}

func TestAFailureToHandleOutputEndsOneSession(t *testing.T) {
	h, failed, log := failureHost(t, func(cfg *Config) {
		cfg.OnTitle = func(_ SessionKey, title string) {
			if title == "fail" {
				panic("title not handled")
			}
		}
	})
	att, other := startRun(t, h, failingRun), startRun(t, h, otherRun)
	viewer := startAttach(t, h, failingRun, "m1", 80, 24, true)
	att.writeOutput(t, "first\r\n")
	waitFor(t, "the first output", func() bool { return strings.Contains(viewer.out.String(), "first") })
	att.writeOutput(t, "\x1b]0;fail\a")
	if err := <-viewer.errCh; err != nil {
		t.Errorf("Attach = %v, want nil", err)
	}
	expectFailed(t, h, failed, log, other, "title not handled")
	if got := recordedOutput(t, h, failingRun); got != "first\r\n" {
		t.Errorf("transcript = %q, want what was handled", got)
	}
}

type failingResize struct{ *fakeAtt }

func (failingResize) Resize(_ context.Context, cols, _ uint) error {
	if cols == 77 {
		panic("resize not handled")
	}
	return nil
}

func TestAFailureToResizeEndsOneSession(t *testing.T) {
	h, failed, log := failureHost(t)
	if err := h.StartSession(context.Background(), RunSession(failingRun), failingResize{newFakeAtt()}); err != nil {
		t.Fatal(err)
	}
	other := startRun(t, h, otherRun)
	viewer := startAttach(t, h, failingRun, "m1", 77, 24, false)
	if err := <-viewer.errCh; err != nil {
		t.Errorf("Attach = %v, want nil", err)
	}
	expectFailed(t, h, failed, log, other, "resize not handled")
}

func TestAFailureToFlushTheTranscriptEndsOneSession(t *testing.T) {
	h, failed, log := failureHost(t)
	startRun(t, h, failingRun)
	other := startRun(t, h, otherRun)
	tr := h.lookup(RunSession(failingRun)).tr
	tr.mu.Lock()
	tr.bw = nil
	tr.mu.Unlock()
	expectFailed(t, h, failed, log, other, "nil pointer")
}

// readAtt closes released once a read of its output returned an error.
type readAtt struct {
	runtime.Attachment
	released chan struct{}
}

func (a readAtt) Stdout() io.Reader { return readEnd{a.Attachment.Stdout(), a.released} }

type readEnd struct {
	io.Reader
	released chan struct{}
}

func (r readEnd) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil {
		close(r.released)
	}
	return n, err
}

func TestAFailedTerminalReleasesItsReader(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail func(*testing.T, *Host)
	}{
		{"resize", func(t *testing.T, h *Host) {
			startAttach(t, h, failingRun, "m1", 77, 24, false)
		}},
		{"checkpoint or flush", func(_ *testing.T, h *Host) {
			tr := h.lookup(RunSession(failingRun)).tr
			tr.mu.Lock()
			defer tr.mu.Unlock()
			tr.bw = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, failed, _ := failureHost(t)
			att := readAtt{failingResize{newFakeAtt()}, make(chan struct{})}
			if err := h.StartSession(context.Background(), RunSession(failingRun), att); err != nil {
				t.Fatal(err)
			}
			tc.fail(t, h)
			<-failed
			select {
			case <-att.released:
			case <-time.After(5 * time.Second):
				t.Fatal("the terminal's output is still being read")
			}
		})
	}
}

type failingStdin struct{ *fakeAtt }

func (failingStdin) Stdin() io.WriteCloser { panic("stdin not handled") }

// held counts the flush goroutines of this process and its open files in
// dir.
func held(t *testing.T, dir string) (flushes, files int) {
	t.Helper()
	stacks := make([]byte, 1<<20)
	stacks = stacks[:goruntime.Stack(stacks, true)]
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skip("open files are read from /proc")
	}
	for _, fd := range fds {
		if path, err := os.Readlink("/proc/self/fd/" + fd.Name()); err == nil && strings.HasPrefix(path, dir) {
			files++
		}
	}
	return strings.Count(string(stacks), "ptyhost.(*castWriter).flushLoop("), files
}

func TestInitialResizeFailureReleasesTranscript(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		att        runtime.Attachment
	}{
		{"resize", "resize not handled", failingResize{newFakeAtt()}},
		{"stdin", "stdin not handled", failingStdin{newFakeAtt()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captureLog(t)
			h, dir := newTestHost(t, func(cfg *Config) { cfg.DefaultCols = 77 })
			flushes, _ := held(t, dir)
			for range 3 {
				var err error
				waitFor(t, "the start to end", func() bool {
					err = h.StartSession(context.Background(), RunSession(failingRun), tc.att)
					return !errors.Is(err, ErrSnapshotPending)
				})
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("StartSession = %v, want %s", err, tc.want)
				}
			}
			waitFor(t, "the transcripts to be released", func() bool {
				nowFlushes, files := held(t, dir)
				return nowFlushes <= flushes && files == 0
			})
			startStored(t, h, RunSession(failingRun)).writeOutput(t, "started")
			waitSnapshot(t, h, failingRun, "started")
		})
	}
}

func TestWaitDeadlineIncludesSessionLock(t *testing.T) {
	h, key, _ := observationSession(t, 64)
	initial, err := h.ObserveSession(key)
	if err != nil {
		t.Fatal(err)
	}
	s := h.lookup(key)
	type result struct {
		wait WaitObservation
		err  error
	}
	done := make(chan result, 1)
	s.mu.Lock()
	go func() {
		wait, waitErr := h.WaitSession(context.Background(), key, WaitRequest{Generation: initial.Generation, AfterOutput: &initial.Position, Timeout: 50 * time.Millisecond})
		done <- result{wait, waitErr}
	}()
	time.Sleep(200 * time.Millisecond)
	err = s.commitOutputLocked([]byte("late"), "")
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.err != nil || got.wait.Matched || !got.wait.TimedOut {
		t.Fatalf("matched = %v, timed out = %v, err = %v, want a timeout alone", got.wait.Matched, got.wait.TimedOut, got.err)
	}
}

func TestASessionEndsWhenItsLastScreenIsNotSaved(t *testing.T) {
	h, _, log := failureHost(t)
	att := startRun(t, h, failingRun)
	s := h.lookup(RunSession(failingRun))
	s.tr.mu.Lock()
	s.tr.bw = nil
	s.tr.mu.Unlock()
	_ = att.outW.Close()
	<-s.done
	if err := h.StopSession(context.Background(), RunSession(failingRun)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "nil pointer") {
		t.Errorf("log lacks the failure:\n%s", log)
	}
}

func TestAFailureToRepairATranscriptIsThatSessionsError(t *testing.T) {
	log := captureLog(t)
	h, _ := newTestHost(t)
	for _, run := range []domain.RunID{failingRun, otherRun} {
		tr, err := newCastWriter(h.transcriptPath(RunSession(run)), 120, 30)
		if err != nil {
			t.Fatal(err)
		}
		tr.output([]byte("stored"))
		if err := tr.close(); err != nil {
			t.Fatal(err)
		}
	}
	repair := repairTranscript
	t.Cleanup(func() { repairTranscript = repair })
	repairTranscript = func(path string) (ScreenSnapshot, error) {
		if path == h.transcriptPath(RunSession(failingRun)) {
			panic("transcript not handled")
		}
		return repair(path)
	}
	var err error
	waitFor(t, "the repair to end", func() bool {
		err = h.StartSession(context.Background(), RunSession(failingRun), newFakeAtt())
		return !errors.Is(err, ErrSnapshotPending)
	})
	if !errors.Is(err, ErrSnapshotUnavailable) || !strings.Contains(err.Error(), "transcript not handled") {
		t.Errorf("StartSession = %v, want the repair's failure", err)
	}
	startStored(t, h, RunSession(otherRun)).writeOutput(t, " and more")
	waitSnapshot(t, h, otherRun, "stored and more")
	for _, text := range []string{"id=" + string(RunSession(failingRun)), "transcript not handled", "goroutine "} {
		if !strings.Contains(log.String(), text) {
			t.Errorf("log lacks %q:\n%s", text, log)
		}
	}
}

type failingConn struct{ io.Reader }

func (failingConn) Write([]byte) (int, error) { panic("viewer not handled") }

func TestAFailureToWriteToAViewerEndsItsAttach(t *testing.T) {
	log := captureLog(t)
	h, _ := newTestHost(t)
	att := startRun(t, h, otherRun)
	kr, kw := io.Pipe()
	defer func() { _ = kw.Close() }()
	attached := make(chan error, 1)
	go func() {
		attached <- h.Attach(context.Background(), RunSession(otherRun), AttachClient{ReadOnly: true, Cols: 80, Rows: 24}, failingConn{kr}, nil)
	}()
	waitFor(t, "the viewer to join", func() bool {
		s := h.lookup(RunSession(otherRun))
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.clients) == 1
	})
	att.writeOutput(t, "still here")
	if err := <-attached; err == nil || !strings.Contains(err.Error(), "viewer not handled") {
		t.Errorf("Attach = %v, want the viewer's failure", err)
	}
	waitSnapshot(t, h, otherRun, "still here")
	if !strings.Contains(log.String(), "goroutine ") {
		t.Errorf("log lacks a stack:\n%s", log)
	}
}
