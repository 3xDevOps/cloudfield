package scheduler

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestCurrentTurnIsNoneBetweenTurns: a session is in a turn only while its
// agent works, or waits on a person for a request of that turn; a turn
// that ended, whatever the session waits on after it, is none.
func TestCurrentTurnIsNoneBetweenTurns(t *testing.T) {
	started := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		e    *supervised
		want bool
	}{
		{"working", &supervised{activity: domain.ActivityWorking}, true},
		{"a permission request of the turn", &supervised{activity: domain.ActivityNeedsYou, pendingInputs: []domain.RunInputRequest{{ID: "req-1"}}}, true},
		{"waiting on tools after the turn", &supervised{activity: domain.ActivityWaitingTools}, false},
		{"an Enhanced agent's background tasks", &supervised{activity: domain.ActivityWorking, acp: true, betweenTurns: true}, false},
		{"a question after the turn", &supervised{activity: domain.ActivityNeedsYou}, false},
		{"idle", &supervised{activity: domain.ActivityIdle}, false},
	} {
		e := tc.e
		e.status, e.turnStartedAt = domain.RunRunning, started
		s := &Scheduler{runs: map[domain.RunID]*supervised{"run-1": e}}
		if at, ok := s.CurrentTurn("run-1"); ok != tc.want || ok && !at.Equal(started) {
			t.Errorf("%s: CurrentTurn = %v, %v; want in a turn %v", tc.name, at, ok, tc.want)
		}
	}
}

// republishEnv is an ended session with a failed publish, the branches its
// card shows, and a count of the publishes tried.
func republishEnv(t *testing.T) (*testEnv, *domain.Run, []protocol.RepublishBranch, *atomic.Int32) {
	t.Helper()
	e := newTestEnv(t, nil)
	ended := endedWithFailedPublish(t, e, "shown")
	var tried atomic.Int32
	e.git.mu.Lock()
	e.git.publishHook = func(domain.RunID) { tried.Add(1) }
	e.git.mu.Unlock()
	return e, ended, protocol.RepublishBranches(e.sched.PublishRefusals(t.Context(), ended)), &tried
}

// TestRepublishAsShownRefusesChangedRows: a card's publish-again tries
// nothing when the session's unpublished branches read otherwise under the
// try's hold, and tries them when they read as shown.
func TestRepublishAsShownRefusesChangedRows(t *testing.T) {
	t.Parallel()
	e, ended, shown, tried := republishEnv(t)
	rows := e.refusals(t, ended.ID)
	rows[0].Head = "h2"
	if err := e.db.SetPublishRefusal(t.Context(), rows[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.RetryPublishAsShown(t.Context(), ended, shown); !errors.Is(err, store.ErrConflict) || tried.Load() != 0 {
		t.Fatalf("publish again of rows that changed = %v, %d tries; want a conflict and none", err, tried.Load())
	}
	now := protocol.RepublishBranches(e.sched.PublishRefusals(t.Context(), ended))
	if _, err := e.sched.RetryPublishAsShown(t.Context(), ended, now); err != nil || tried.Load() == 0 {
		t.Fatalf("publish again of the rows as shown = %v, %d tries", err, tried.Load())
	}
}

// TestRepublishAsShownCommitsNothing: a card's publish-again of a session
// with a failed final commit is refused: it publishes only commits already
// made.
func TestRepublishAsShownCommitsNothing(t *testing.T) {
	t.Parallel()
	e, ended, _, tried := republishEnv(t)
	rows := e.refusals(t, ended.ID)
	rows[0].Outcome, rows[0].Head = domain.PublishCommitFailed, ""
	if err := e.db.SetPublishRefusal(t.Context(), rows[0]); err != nil {
		t.Fatal(err)
	}
	shown := protocol.RepublishBranches(e.sched.PublishRefusals(t.Context(), ended))
	e.git.mu.Lock()
	before := len(e.git.commits[ended.ID])
	e.git.mu.Unlock()
	_, err := e.sched.RetryPublishAsShown(t.Context(), ended, shown)
	e.git.mu.Lock()
	commits := len(e.git.commits[ended.ID]) - before
	e.git.mu.Unlock()
	if !errors.Is(err, ErrInvalidTransition) || tried.Load() != 0 || commits != 0 {
		t.Fatalf("publish again with a failed commit = %v, %d tries, %d commits; want it refused untried", err, tried.Load(), commits)
	}
}
