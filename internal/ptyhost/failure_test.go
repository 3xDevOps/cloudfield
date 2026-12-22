package ptyhost

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

type failedSession struct {
	key SessionKey
	err error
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
	if active := h.ActiveSessions(string(RunSession(failingRun))); len(active) != 0 {
		t.Errorf("active sessions = %v, want none", active)
	}
	_, _ = h.Snapshot(failingRun)
	if _, _, _, err := h.SessionGeometry(RunSession(failingRun)); err != nil {
		t.Errorf("SessionGeometry: %v", err)
	}
	if err := h.StopSession(context.Background(), RunSession(failingRun)); err != nil {
		t.Errorf("StopSession: %v", err)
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
		cfg.OnFailed = func(key SessionKey, err error) { failed <- failedSession{key, err} }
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
