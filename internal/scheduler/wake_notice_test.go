package scheduler

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A prompt sent while a wake runs waits for it and then goes to the agent,
// so the wake's notice must be in the conversation before the wake lets any
// caller go; recorded later, it lands inside the prompt's turn.
func TestAWakeRecordsItsNoticeBeforeItReleasesItsCallers(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()

	var atNotice []SleepState
	e.pty.mu.Lock()
	e.pty.onAnnotate = func(r domain.RunID, _ string) {
		if r == run.ID {
			atNotice = append(atNotice, e.sched.Sleep(run.ID))
		}
	}
	e.pty.mu.Unlock()

	entry.lifecycleMu.Lock()
	woke := make(chan error, 1)
	go func() { woke <- e.sched.WakeRun(t.Context(), run.ID, e.member.ID) }()
	waitFor(t, "the wake to start", func() bool { return e.sched.Sleep(run.ID).Waking })
	type waited struct {
		err   error
		items []acphost.Item
	}
	waiter := make(chan waited, 1)
	go func() {
		err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID)
		page, herr := e.sched.ACPHistory(run.ID, 0, 0)
		if err == nil {
			err = herr
		}
		waiter <- waited{err, page.Items}
	}()
	entry.lifecycleMu.Unlock()

	if err := <-woke; err != nil {
		t.Fatalf("the wake: %v", err)
	}
	w := <-waiter
	if w.err != nil {
		t.Fatalf("the caller that waited on the wake: %v", w.err)
	}
	if len(atNotice) != 1 || !atNotice[0].Waking || atNotice[0].AsleepSince == nil {
		t.Fatalf("the session read as %+v when the wake recorded its notice, want once, still asleep and waking", atNotice)
	}
	if !noticed("Woke from sleep", "")(w.items) {
		t.Fatal("WakeRun returned to the caller that waited on the wake before the wake's notice was in the conversation")
	}
}
