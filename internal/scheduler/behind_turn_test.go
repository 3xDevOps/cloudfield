package scheduler

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// queuedPrompts stands in for prompts marked queued behind a run's turn:
// since, in nanoseconds, zero for none, and later for one queued after it.
type queuedPrompts struct {
	store.Store
	since, later atomic.Int64
}

func (q *queuedPrompts) OldestQueuedPrompt(_ context.Context, _ domain.RunID, newest int) (time.Time, error) {
	at := q.since.Load()
	if later := q.later.Load(); later != 0 && (newest == 1 || at == 0) {
		at = later
	}
	if at != 0 {
		return time.Unix(0, at).UTC(), nil
	}
	return time.Time{}, nil
}

// quietEnhancedTurn is an Enhanced session whose turn waits for ever and
// which the stall check has parked as quiet. ahead moves the scheduler's
// clock, which is how a test lets thirty minutes pass.
func quietEnhancedTurn(t *testing.T) (e *testEnv, run *domain.Run, prompts *queuedPrompts, ahead *atomic.Int64) {
	t.Helper()
	ahead = &atomic.Int64{}
	e, _ = newACPEnv(t, func(cfg *Config) {
		prompts = &queuedPrompts{Store: cfg.Store}
		cfg.Store = prompts
		cfg.FirstEventGrace = time.Hour
		cfg.Now = func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
	})
	run = e.launchACP(t, acpmock.PromptWait)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	waitFor(t, "the turn to start", func() bool {
		sess := e.sched.acp.session(run.ID)
		return sess != nil && sess.State().TurnInFlight
	})
	quietFor(t, e)
	if row := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention); !strings.HasPrefix(row.Reason, stalledReasonPrefix) {
		t.Fatalf("got %s %q, want the quiet turn parked", row.Activity, row.Reason)
	}
	return e, run, prompts, ahead
}

func refreshed(t *testing.T, e *testEnv, s *Scheduler, run domain.RunID) *domain.Run {
	t.Helper()
	s.refreshActivities(t.Context())
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The rule rests on what the agent session reports: a turn in flight, no
// progress for thirty minutes, and a prompt its queue still holds that has
// waited as long. The turn's own prompt keeps its mark in the store until
// the turn's first update and is not behind it: interrupting would cancel
// it.
func TestAPromptBehindAQuietEnhancedTurnNeedsYou(t *testing.T) {
	t.Parallel()
	e, run, prompts, ahead := quietEnhancedTurn(t)
	half := int64(31 * time.Minute)
	prompts.since.Store(time.Now().Add(-time.Hour).UnixNano())
	ahead.Store(half)
	if r := refreshed(t, e, e.sched, run.ID); r.NeedsAttention(false) || e.sched.Stalled(run.ID, r.Activity) != "" {
		t.Fatalf("the turn's own prompt, still marked queued: %s %q, want the quiet turn and no need", r.Activity, r.Reason)
	}
	ahead.Store(0)
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptWait}, false, nil); err != nil {
		t.Fatal(err)
	}
	queued := time.Now().UTC()
	prompts.later.Store(queued.UnixNano())
	// The prompt has waited a moment, then long enough behind a turn that
	// has not been quiet as long, which is not this rule's.
	if r := refreshed(t, e, e.sched, run.ID); r.NeedsAttention(false) {
		t.Fatalf("a prompt queued a moment ago: %s %q, want no need yet", r.Activity, r.Reason)
	}
	prompts.later.Store(queued.Add(-time.Hour).UnixNano())
	if r := refreshed(t, e, e.sched, run.ID); r.NeedsAttention(false) {
		t.Fatalf("an old prompt behind a turn quiet for a moment: %s %q, want no need yet", r.Activity, r.Reason)
	}
	prompts.later.Store(queued.UnixNano())
	ahead.Store(half)
	stalled := refreshed(t, e, e.sched, run.ID)
	want := waitBrokenReasonPrefix + "a message has waited since " + queued.Format("2006-01-02 15:04 UTC") +
		" behind a turn that shows no progress: interrupt the turn, or wait for it"
	if stalled.Activity != domain.ActivityNeedsYou || stalled.Reason != want || e.sched.Stalled(run.ID, stalled.Activity) != domain.StallMessageBehindTurn ||
		e.sched.Cause(run.ID, stalled.Activity) != events.CauseStall {
		t.Fatalf("thirty-one minutes on: %s %q stalled %q, want needs-you %q", stalled.Activity, stalled.Reason, e.sched.Stalled(run.ID, stalled.Activity), want)
	}
	// Later reads announce nothing, and the prompt delivered ends it.
	sub := e.subscribe(t)
	for range 2 {
		e.sched.refreshActivities(t.Context())
		expectNoStatusEvent(t, sub, run.ID, "a later read of the same stall")
	}
	prompts.since.Store(0)
	prompts.later.Store(0)
	if r := refreshed(t, e, e.sched, run.ID); r.NeedsAttention(false) || !strings.HasPrefix(r.Reason, stalledReasonPrefix) {
		t.Fatalf("nothing waits any more: %s %q, want the quiet turn again", r.Activity, r.Reason)
	}
}

// A stall is announced once: a restart adopts the session, which replays
// its turn's start a little later than it was recorded and holds no prompt
// until the prompt is delivered again. Neither ends the stall.
func TestARestartAnnouncesNoMessageBehindATurnAgain(t *testing.T) {
	t.Parallel()
	e, run, prompts, ahead := quietEnhancedTurn(t)
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptWait}, false, nil); err != nil {
		t.Fatal(err)
	}
	prompts.later.Store(time.Now().UnixNano())
	ahead.Store(int64(31 * time.Minute))
	before := refreshed(t, e, e.sched, run.ID)
	if e.sched.Stalled(run.ID, before.Activity) != domain.StallMessageBehindTurn {
		t.Fatalf("got %s %q, want the stall", before.Activity, before.Reason)
	}
	// The restarted server's clock is the real one again.
	ahead.Store(0)
	next := e.restart(t, e.sched)
	waitFor(t, "the adopted session", func() bool {
		sess := next.acp.session(run.ID)
		return sess != nil && sess.State().TurnInFlight
	})
	for range 3 {
		after := refreshed(t, e, next, run.ID)
		if after.StatusSeq != before.StatusSeq || after.Reason != before.Reason || next.Stalled(run.ID, after.Activity) != domain.StallMessageBehindTurn {
			t.Fatalf("after the restart: %s %q seq %d, want %q seq %d still", after.Activity, after.Reason, after.StatusSeq, before.Reason, before.StatusSeq)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A Standard session's quiet turn is the stall check's guess, with no
// agent session to ask: it stays Possibly stalled whatever waits.
func TestAStandardSessionIsNotBehindItsTurn(t *testing.T) {
	t.Parallel()
	var prompts *queuedPrompts
	e := newOwedEnv(t, func(cfg *Config) {
		prompts = &queuedPrompts{Store: cfg.Store}
		cfg.Store = prompts
	})
	quietFor(t, e.testEnv)
	e.waitStoreStatus(t, e.run.ID, domain.RunNeedsAttention)
	e.parked(time.Hour)
	prompts.since.Store(time.Now().Add(-time.Hour).UnixNano())
	e.mail(t, e.peer.ID, "", "waiting", time.Hour)
	if r := refreshed(t, e.testEnv, e.sched, e.run.ID); r.NeedsAttention(false) || !strings.HasPrefix(r.Reason, stalledReasonPrefix) {
		t.Fatalf("a Standard session with mail and a prompt behind a quiet turn: %s %q, want Possibly stalled", r.Activity, r.Reason)
	}
}

// A session the server holds for memory cannot go on, and its agent session
// reports nothing: a message that has waited thirty minutes for it is shown
// with that reason, and nobody is told to interrupt.
func TestAMessageForASessionTheServerHoldsNeedsYou(t *testing.T) {
	t.Parallel()
	e, run, prompts, _ := quietEnhancedTurn(t)
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptWait}, false, nil); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	e.sched.runs[run.ID].paused, e.sched.runs[run.ID].asleepSince = true, time.Now().UTC()
	e.sched.mu.Unlock()
	queued := time.Now().UTC().Add(-29 * time.Minute)
	prompts.later.Store(queued.UnixNano())
	if r := refreshed(t, e, e.sched, run.ID); r.NeedsAttention(false) {
		t.Fatalf("a message 29 minutes old for a held session: %s %q, want no need yet", r.Activity, r.Reason)
	}
	queued = queued.Add(-2 * time.Minute)
	prompts.later.Store(queued.UnixNano())
	want := waitBrokenReasonPrefix + "the server holds this session for memory and a message has waited since " +
		queued.Format("2006-01-02 15:04 UTC") + ": it goes on when the server has memory for it"
	if r := refreshed(t, e, e.sched, run.ID); r.Activity != domain.ActivityNeedsYou || r.Reason != want ||
		e.sched.Stalled(run.ID, r.Activity) != domain.StallMessageBehindTurn {
		t.Fatalf("a message 31 minutes old for a held session: %s %q, want needs-you %q", r.Activity, r.Reason, want)
	}
}
