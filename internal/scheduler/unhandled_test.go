package scheduler

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

func (l *logLines) hasFailure(t *testing.T, run domain.RunID, failure string) {
	t.Helper()
	l.mu.Lock()
	log := l.buf.String()
	l.mu.Unlock()
	for line := range strings.Lines(log) {
		if strings.Contains(line, "level=ERROR") && strings.Contains(line, "id="+string(run)+" ") &&
			strings.Contains(line, failure) && strings.Contains(line, "goroutine ") {
			return
		}
	}
	t.Errorf("log lacks the failure %q of %s with its stack:\n%s", failure, run, log)
}

// failFor is the run a fake of these tests fails for.
type failFor struct{ run atomic.Value }

func (f *failFor) set(run domain.RunID) { f.run.Store(run) }

func (f *failFor) is(run domain.RunID) bool {
	got, _ := f.run.Load().(domain.RunID)
	return got == run
}

type failingPTY struct {
	*fakePTY
	fail *failFor
}

func (p failingPTY) LastLine(ctx context.Context, run domain.RunID, wait time.Duration) (string, error) {
	if p.fail.is(run) {
		panic("last line not handled")
	}
	return p.fakePTY.LastLine(ctx, run, wait)
}

type failingGit struct {
	*fakeGit
	fail *failFor
}

func (g failingGit) CommitAll(ctx context.Context, run domain.RunID, message string, author domain.GitIdentity, key []byte) (string, error) {
	if g.fail.is(run) {
		panic("work not handled")
	}
	return g.fakeGit.CommitAll(ctx, run, message, author, key)
}

func (e *testEnv) launchHeadless(t *testing.T, task string) (*domain.Run, *fakeContainer) {
	t.Helper()
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, "fake", domain.LaunchHeadless)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	return run, e.rt.byName(string(run.ID))
}

func (e *testEnv) waitRemoved(t *testing.T, run domain.RunID) {
	t.Helper()
	waitFor(t, "the sandbox and record of "+string(run)+" to go", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run] == nil && e.rt.byName(string(run)) == nil
	})
}

// completes checks that another session's exit is handled to its end.
func (e *testEnv) completes(t *testing.T, run domain.RunID, c *fakeContainer) {
	t.Helper()
	c.exitNow(0)
	if row := e.waitStoreStatus(t, run, domain.RunCompleted); row.Reason != exitedCompletedReason {
		t.Errorf("the other session's reason = %q, want %q", row.Reason, exitedCompletedReason)
	}
	e.waitRemoved(t, run)
}

func TestAnExitTheServerFailsToHandleEndsItsSessionAsFailed(t *testing.T) {
	log, fail := captureLog(t), &failFor{}
	e := newTestEnv(t, func(cfg *Config) { cfg.PTY = failingPTY{cfg.PTY.(*fakePTY), fail} })
	run, c := e.launchHeadless(t, "one")
	other, otherC := e.launchHeadless(t, "two")
	fail.set(run.ID)
	c.exitNow(1)
	row := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	if want := "Cloudfield could not handle this session's end: last line not handled"; row.Reason != want {
		t.Errorf("reason = %q, want %q", row.Reason, want)
	}
	e.waitRemoved(t, run.ID)
	log.hasFailure(t, run.ID, "last line not handled")
	e.completes(t, other.ID, otherC)
}

func TestAnEndJobTheServerFailsToRunIsTriedAgain(t *testing.T) {
	log, fail := captureLog(t), &failFor{}
	e := newTestEnv(t, func(cfg *Config) { cfg.Git = failingGit{cfg.Git.(*fakeGit), fail} })
	run, c := e.launchHeadless(t, "one")
	other, otherC := e.launchHeadless(t, "two")
	fail.set(run.ID)
	entry := e.entryOf(run.ID)
	c.exitNow(0)
	row := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	const want = "Cloudfield could not handle this session's end: work not handled"
	if row.Reason != want {
		t.Errorf("reason = %q, want %q", row.Reason, want)
	}
	waitFor(t, "the end to wait for its next try", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return entry.endDone == nil
	})
	if got := e.sched.Sandbox(run.ID); got.Error != want || got.RetryAt == "" {
		t.Errorf("sandbox = %+v, want the failure and the next try", got)
	}
	log.hasFailure(t, run.ID, "work not handled")
	e.completes(t, other.ID, otherC)

	fail.set("")
	e.sched.updateEnd(entry, func(i *endIntent) { i.RetryAt = time.Time{} })
	e.sched.drainOne(t.Context())
	e.waitRemoved(t, run.ID)
	if commits := e.git.commitsFor(run.ID); len(commits) != 1 {
		t.Errorf("commits = %q, want the session's work once", commits)
	}
}

func TestATerminalTheServerFailsToHandleNeedsAPerson(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "one")
	other, _ := e.launchFake(t, "two")
	e.sched.SessionUnhandled(run.ID, "terminal", errors.New("title not handled"))
	row := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if want := "Cloudfield could not handle this session's terminal: title not handled"; row.Reason != want || row.Activity != domain.ActivityNeedsYou {
		t.Errorf("reason = %q, activity %s; want %q, %s", row.Reason, row.Activity, want, domain.ActivityNeedsYou)
	}
	if row, err := e.db.GetRun(t.Context(), other.ID); err != nil || row.Status != domain.RunRunning {
		t.Errorf("the other session = %+v, %v; want running", row, err)
	}
}

func TestStartTakesUpTheOtherSessionsWhenOneFails(t *testing.T) {
	log := captureLog(t)
	e := newTestEnv(t, nil)
	run, c := e.launchHeadless(t, "one")
	other, otherC := e.launchHeadless(t, "two")
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	e.rt.attachHook = func(_ context.Context, id runtime.ID) (runtime.Attachment, error) {
		if id == c.id {
			panic("stored session not handled")
		}
		pr, pw := io.Pipe()
		att := &fakeAttachment{c: otherC, pr: pr, pw: pw}
		otherC.mu.Lock()
		defer otherC.mu.Unlock()
		otherC.atts = append(otherC.atts, att)
		return att, nil
	}
	e.rt.mu.Unlock()
	e.sched = e.newScheduler(t, e.rt, newFakePTY())
	ctx, stop := context.WithCancel(t.Context())
	started := make(chan error, 1)
	go func() { started <- e.sched.Start(ctx) }()
	defer func() {
		stop()
		if err := <-started; err != nil {
			t.Errorf("Start: %v", err)
		}
	}()
	select {
	case <-e.sched.RecoveryReady():
	case <-time.After(waitTimeout):
		t.Fatal("the scheduler did not start")
	}
	row := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if want := "Cloudfield could not handle this session's restart: stored session not handled"; row.Reason != want {
		t.Errorf("reason = %q, want %q", row.Reason, want)
	}
	log.hasFailure(t, run.ID, "stored session not handled")
	e.completes(t, other.ID, otherC)
	c.exitNow(0)
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
}
