package ptyhost

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	xterm "github.com/gitpod-io/xterm-go"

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

func receive[T any](t *testing.T, what string, from <-chan T) (got T) {
	t.Helper()
	select {
	case got = <-from:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
	return got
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
	got := receive(t, "the failure", failed)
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
	if err := receive(t, "the attach to end", viewer.errCh); err != nil {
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
	if err := receive(t, "the attach to end", viewer.errCh); err != nil {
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
			receive(t, "the failure", failed)
			receive(t, "the read of the terminal's output to end", att.released)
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

// askedContext closes asked when a call first asks whether it is canceled.
type askedContext struct {
	context.Context
	once  sync.Once
	asked chan struct{}
}

func (c *askedContext) Err() error {
	c.once.Do(func() { close(c.asked) })
	return c.Context.Err()
}

func TestWaitDeadlineIncludesSessionLock(t *testing.T) {
	const timeout = 50 * time.Millisecond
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
	ctx := &askedContext{Context: context.Background(), asked: make(chan struct{})}
	s.mu.Lock()
	go func() {
		wait, waitErr := h.WaitSession(ctx, key, WaitRequest{Generation: initial.Generation, AfterOutput: &initial.Position, Timeout: timeout})
		done <- result{wait, waitErr}
	}()
	// The wait fixed its deadline before it first asked.
	receive(t, "the wait to begin", ctx.asked)
	<-time.After(timeout)
	err = s.commitOutputLocked([]byte("late"), "")
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := receive(t, "the wait to end", done); got.err != nil || got.wait.Matched || !got.wait.TimedOut {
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
	receive(t, "the end", s.done)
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
	original := reconstructSnapshot
	t.Cleanup(func() { reconstructSnapshot = original })
	reconstructSnapshot = func(path string) (recordedScreen, error) {
		if path == h.transcriptPath(RunSession(failingRun)) {
			panic("transcript not handled")
		}
		return original(path)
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

// stopTracking makes the next output the screen is given fail in its mirror
// of the parser.
func stopTracking(screen *terminalScreen) { screen.continuationParser = nil }

func TestAScreenThatIsOffKeepsLaterOutput(t *testing.T) {
	log := captureLog(t)
	h, _ := newTestHost(t)
	att := startRun(t, h, failingRun)
	att.writeOutput(t, "first \x1b[3")
	waitSnapshot(t, h, failingRun, "first \x1b[3")
	s := h.lookup(RunSession(failingRun))
	s.mu.Lock()
	stopTracking(s.screen)
	s.mu.Unlock()
	att.writeOutput(t, "1msecond")
	waitSnapshot(t, h, failingRun, "first \x1b[31msecond")
	s.mu.Lock()
	s.screen.continuationParser = xterm.NewEscapeSequenceParser()
	calls := 0
	s.screen.continuationParser.RegisterCsiHandler(xterm.FunctionIdentifier{Final: 'm'}, func(*xterm.Params) bool {
		calls++
		return true
	})
	s.mu.Unlock()
	att.writeOutput(t, " \x1b[0mthird")
	waitSnapshot(t, h, failingRun, "first \x1b[31msecond \x1b[0mthird")
	s.mu.Lock()
	defer s.mu.Unlock()
	if calls != 0 {
		t.Errorf("the parser took output %d times once off, want none", calls)
	}
	if n := strings.Count(log.String(), "the session's screen is off"); n != 1 {
		t.Errorf("logged %d times, want 1:\n%s", n, log)
	}
}

func TestARepairReportsAScreenThatIsOff(t *testing.T) {
	store := func(t *testing.T, h *Host, output string) string {
		t.Helper()
		path := h.transcriptPath(RunSession(failingRun))
		tr, err := newCastWriter(path, 120, 30)
		if err != nil {
			t.Fatal(err)
		}
		tr.output([]byte(output))
		if err := tr.close(); err != nil {
			t.Fatal(err)
		}
		return path
	}
	wantLogged := func(t *testing.T, log *sink) {
		t.Helper()
		for _, text := range []string{"level=ERROR", "restore run-failing.cast", "goroutine "} {
			if !strings.Contains(log.String(), text) {
				t.Errorf("log lacks %q:\n%s", text, log)
			}
		}
	}
	t.Run("write", func(t *testing.T) {
		log := captureLog(t)
		h, _ := newTestHost(t)
		store(t, h, recordedOutputs[0].output)
		waitSnapshot(t, h, failingRun, recordedOutputs[0].output)
		wantLogged(t, log)
	})
	t.Run("parser", func(t *testing.T) {
		log := captureLog(t)
		h, _ := newTestHost(t)
		path := store(t, h, "stored")
		original := reconstructSnapshot
		t.Cleanup(func() { reconstructSnapshot = original })
		reconstructSnapshot = func(string) (recordedScreen, error) {
			screen, err := newTerminalScreen(120, 30)
			if err != nil {
				return recordedScreen{}, err
			}
			screen.work = "restore run-failing.cast"
			stopTracking(screen)
			screen.write([]byte("stored"))
			return recordedScreen{screen: screen}, nil
		}
		var err error
		waitFor(t, "the repair to end", func() bool {
			_, err = h.Snapshot(failingRun)
			return !errors.Is(err, ErrSnapshotPending)
		})
		if !errors.Is(err, ErrSnapshotUnavailable) || !strings.Contains(err.Error(), "nil pointer") {
			t.Errorf("Snapshot = %v, want why the screen is off", err)
		}
		if _, err := os.Stat(checkpointPath(path)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("checkpoint: %v, want none saved", err)
		}
		wantLogged(t, log)
		if got := recordedOutput(t, h, failingRun); got != "stored" {
			t.Errorf("transcript = %q, want stored", got)
		}
		startStored(t, h, RunSession(failingRun)).writeOutput(t, " and more")
		waitSnapshot(t, h, failingRun, "stored and more")
	})
}

func TestAFailedFlushClosesTheTranscript(t *testing.T) {
	h, failed, _ := failureHost(t)
	startRun(t, h, failingRun)
	tr := h.lookup(RunSession(failingRun)).tr
	tr.mu.Lock()
	file := tr.f
	tr.bw = nil
	tr.mu.Unlock()
	receive(t, "the failure", failed)
	if _, err := file.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Errorf("Stat of the transcript = %v, want %v", err, os.ErrClosed)
	}
}

// lockedLog counts the lines logged while mu is locked.
type lockedLog struct {
	slog.Handler
	mu     *sync.Mutex
	lines  atomic.Int32
	locked atomic.Int32
}

func (l *lockedLog) Enabled(context.Context, slog.Level) bool { return true }

func (l *lockedLog) Handle(context.Context, slog.Record) error {
	l.lines.Add(1)
	if !l.mu.TryLock() {
		l.locked.Add(1)
		return nil
	}
	l.mu.Unlock()
	return nil
}

func TestATerminalsFailureIsLoggedWithItsLockFree(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail func(*testing.T, *session, *fakeAtt)
	}{
		{"record output", func(t *testing.T, s *session, att *fakeAtt) {
			_ = s.tr.f.Close()
			att.writeOutput(t, "output")
		}},
		{"finish", func(_ *testing.T, s *session, att *fakeAtt) {
			s.mu.Lock()
			s.tr.bw = nil
			s.mu.Unlock()
			_ = att.outW.Close()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captureLog(t)
			h, _ := newTestHost(t, func(cfg *Config) { cfg.DurableHistory = true })
			att := startRun(t, h, failingRun)
			s := h.lookup(RunSession(failingRun))
			log := &lockedLog{mu: &s.mu}
			slog.SetDefault(slog.New(log))
			tc.fail(t, s, att)
			receive(t, "the end", s.done)
			if log.lines.Load() == 0 || log.locked.Load() != 0 {
				t.Errorf("%d of %d lines were logged under the session's lock, want none of some", log.locked.Load(), log.lines.Load())
			}
		})
	}
}

func TestLaterWorkSavesNoCheckpointOfOutputAppliedInPart(t *testing.T) {
	for _, tc := range []struct {
		name string
		work func(*session) error
	}{
		{"output", func(s *session) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.commitOutputLocked([]byte("later"), "")
		}},
		{"resize", func(s *session) error {
			s.mu.Lock()
			s.cols, s.rows = 90, 20
			s.geoGen++
			s.mu.Unlock()
			return s.applyResizeContext(context.Background())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newTestHost(t)
			startRun(t, h, failingRun)
			s := h.lookup(RunSession(failingRun))
			s.mu.Lock()
			s.applying = true
			s.mu.Unlock()
			if err := tc.work(s); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if capture, err := s.captureCheckpointLocked(); capture != nil || err != nil {
				t.Errorf("checkpoint = %+v, %v; want none", capture, err)
			}
		})
	}
}

func TestACheckpointIsOfTheScreenThatHasItsOutput(t *testing.T) {
	h, failed, _ := failureHost(t, func(cfg *Config) {
		cfg.DurableHistory = true
		cfg.OnTitle = func(_ SessionKey, title string) {
			if title == "fail" {
				panic("title not handled")
			}
		}
	})
	att := startRun(t, h, failingRun)
	att.writeOutput(t, "first ")
	waitSnapshot(t, h, failingRun, "first ")
	att.writeOutput(t, "second \x1b]0;fail\a")
	receive(t, "the failure", failed)
	if got := recordedOutput(t, h, failingRun); got != "first second \x1b]0;fail\a" {
		t.Fatalf("transcript = %q, want all the output", got)
	}
	startStored(t, h, RunSession(failingRun)).writeOutput(t, "third")
	waitSnapshot(t, h, failingRun, "first second third")
}
