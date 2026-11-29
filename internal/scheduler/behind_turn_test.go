package scheduler

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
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

// quietTurnEnv is a session whose turn the stall check parked as quiet.
func quietTurnEnv(t *testing.T) (*owedEnv, *queuedPrompts) {
	t.Helper()
	var prompts *queuedPrompts
	e := newOwedEnv(t, func(cfg *Config) {
		prompts = &queuedPrompts{Store: cfg.Store}
		cfg.Store = prompts
	})
	quietFor(t, e.testEnv)
	if row := e.waitStoreStatus(t, e.run.ID, domain.RunNeedsAttention); !strings.HasPrefix(row.Reason, stalledReasonPrefix) || row.Activity != domain.ActivityWaiting {
		t.Fatalf("got %s %q, want the quiet turn parked", row.Activity, row.Reason)
	}
	// Parked an hour ago, unless a test says otherwise.
	e.parked(time.Hour)
	return e, prompts
}

func (e *owedEnv) wantBehindTurn(t *testing.T, what string, since time.Time) *domain.Run {
	t.Helper()
	row := e.row(t)
	want := waitBrokenReasonPrefix + "a message has waited since " + since.UTC().Format("2006-01-02 15:04 UTC") +
		" behind a turn that shows no progress: interrupt the turn, or wait for it"
	if row.Activity != domain.ActivityNeedsYou || row.Reason != want || !row.NeedsAttention(false) {
		t.Fatalf("%s: got %s %q, want needs-you %q", what, row.Activity, row.Reason, want)
	}
	if got := e.sched.Stalled(e.run.ID, row.Activity); got != domain.StallMessageBehindTurn {
		t.Fatalf("%s: stalled %q, want %q", what, got, domain.StallMessageBehindTurn)
	}
	// What chose the state is still the stall, which a late start notice of
	// the parked turn is told by.
	if got := e.sched.Cause(e.run.ID, row.Activity); got != events.CauseStall {
		t.Fatalf("%s: cause %q, want %q", what, got, events.CauseStall)
	}
	return row
}

// A quiet turn alone is a guess and asks nobody. Mail that has waited thirty
// minutes behind it is a fact: the session needs a person, once, and goes
// back to the guess when the mail is read.
func TestMailBehindAQuietTurnNeedsYou(t *testing.T) {
	t.Parallel()
	e, _ := quietTurnEnv(t)
	quiet := e.wantQuiet(t, "a quiet turn with nothing waiting")
	e.mail(t, e.peer.ID, "", "newer", 29*time.Minute)
	e.wantQuiet(t, "mail that has waited 29 minutes")
	oldest := e.mail(t, e.peer.ID, "", "older", 31*time.Minute)
	stalled := e.wantBehindTurn(t, "mail that has waited 31 minutes", oldest.CreatedAt)
	sub := e.subscribe(t)
	e.sched.refreshActivities(t.Context())
	expectNoStatusEvent(t, sub, e.run.ID, "a second look at the same stall")
	if row := e.row(t); row.StatusSeq != stalled.StatusSeq {
		t.Fatalf("a second look moved the status sequence from %d to %d", stalled.StatusSeq, row.StatusSeq)
	}
	if _, _, _, err := e.db.DeliverRunMessages(t.Context(), e.run.ID, "", 10); err != nil {
		t.Fatal(err)
	}
	if row := e.wantQuiet(t, "its mail read"); row.Activity != quiet.Activity || row.Reason != quiet.Reason || e.sched.Cause(e.run.ID, row.Activity) != events.CauseStall {
		t.Fatalf("after the read: %s %q, want %s %q again", row.Activity, row.Reason, quiet.Activity, quiet.Reason)
	}
}

// Both facts hold for thirty minutes: a turn parked as quiet a moment ago,
// for example the one a wake just started for mail that waited out the turn
// before, is not yet this rule's.
func TestAMessageWaitsBehindTheQuietTurnNotBeforeIt(t *testing.T) {
	t.Parallel()
	e, _ := quietTurnEnv(t)
	e.parked(29 * time.Minute)
	oldest := e.mail(t, e.peer.ID, "", "from before the turn went quiet", 3*time.Hour)
	e.wantQuiet(t, "old mail behind a turn quiet for 29 minutes")
	e.parked(31 * time.Minute)
	e.wantBehindTurn(t, "old mail behind a turn quiet for 31 minutes", oldest.CreatedAt)
}

// A turn that reported a wait on its way and then went quiet is still a
// turn in progress: the stall stays this rule's, and does not turn into the
// wait it reported.
func TestAMessageBehindATurnThatReportedAWait(t *testing.T) {
	t.Parallel()
	e := newOwedEnv(t, nil)
	if err := e.sched.ReportWaiting(t.Context(), e.run.ID, "wait-ci", protocol.CoordWaitingForCI, "CI on #582", time.Now()); err != nil {
		t.Fatal(err)
	}
	quietFor(t, e.testEnv)
	if row := e.waitStoreStatus(t, e.run.ID, domain.RunNeedsAttention); !strings.HasPrefix(row.Reason, stalledReasonPrefix) {
		t.Fatalf("got %q, want the quiet turn parked", row.Reason)
	}
	e.parked(time.Hour)
	oldest := e.mail(t, e.peer.ID, "", "waiting", time.Hour)
	stalled := e.wantBehindTurn(t, "mail behind a quiet turn that reported a wait", oldest.CreatedAt)
	for range 3 {
		if row := e.row(t); row.Reason != stalled.Reason || row.StatusSeq != stalled.StatusSeq {
			t.Fatalf("a later sweep: %s %q seq %d, want %q seq %d still", row.Activity, row.Reason, row.StatusSeq, stalled.Reason, stalled.StatusSeq)
		}
	}
	// The turn ends: its reported wait shows, and the mail is owed a wake
	// from then.
	if err := e.sched.ReportAgentState(t.Context(), e.run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	if row := e.wantQuiet(t, "the turn ended"); row.Activity != domain.ActivityWaitingCI {
		t.Fatalf("the turn ended: %s %q, want waiting for CI", row.Activity, row.Reason)
	}
	e.parked(11 * time.Minute)
	if row := e.row(t); e.sched.Stalled(e.run.ID, row.Activity) != domain.StallOwedWake {
		t.Fatalf("eleven minutes after its end: %s %q, want an owed wake", row.Activity, row.Reason)
	}
}

// Mail that was not to reach the agent is not waiting behind its turn: a
// protected session's, and that of an agent mail does not wake. A prompt
// queued for the turn's end still is.
func TestMailNotMeantForTheAgentIsNotBehindItsTurn(t *testing.T) {
	t.Parallel()
	t.Run("protected", func(t *testing.T) {
		t.Parallel()
		e, _ := quietTurnEnv(t)
		if err := e.db.SetRunProtected(t.Context(), e.run.ID, true); err != nil {
			t.Fatal(err)
		}
		e.mail(t, e.peer.ID, "", "to a protected session", time.Hour)
		e.wantQuiet(t, "a protected session's mail")
	})
	t.Run("mail does not wake its agent", func(t *testing.T) {
		t.Parallel()
		e, prompts := quietTurnEnv(t)
		e.sched.mu.Lock()
		e.sched.runs[e.run.ID].idleWake = false
		e.sched.mu.Unlock()
		e.mail(t, e.peer.ID, "", "to a session mail cannot wake", time.Hour)
		e.wantQuiet(t, "mail to an agent it does not wake")
		queued := time.Now().UTC().Add(-time.Hour)
		prompts.since.Store(queued.UnixNano())
		e.wantBehindTurn(t, "a prompt queued an hour ago", queued)
	})
	t.Run("paused", func(t *testing.T) {
		t.Parallel()
		e, _ := quietTurnEnv(t)
		oldest := e.mail(t, e.peer.ID, "", "waiting", time.Hour)
		e.wantBehindTurn(t, "mail behind a quiet turn", oldest.CreatedAt)
		e.sched.mu.Lock()
		e.sched.runs[e.run.ID].paused = true
		e.sched.mu.Unlock()
		if row := e.row(t); row.Activity == domain.ActivityNeedsYou {
			t.Fatalf("paused: %s %q, want no need", row.Activity, row.Reason)
		}
	})
}

// A prompt queued for the end of the turn counts as mail does.
func TestAPromptQueuedBehindAQuietTurnNeedsYou(t *testing.T) {
	t.Parallel()
	e, prompts := quietTurnEnv(t)
	queued := time.Now().UTC().Add(-29 * time.Minute)
	prompts.since.Store(queued.UnixNano())
	e.wantQuiet(t, "a prompt queued 29 minutes ago")
	queued = queued.Add(-2 * time.Minute)
	prompts.since.Store(queued.UnixNano())
	e.wantBehindTurn(t, "a prompt queued 31 minutes ago", queued)
	prompts.since.Store(0)
	e.wantQuiet(t, "the prompt delivered")
}

// A session that works, and one that rests with no turn, are not this
// rule's: the first is thinking, and the second's unread mail is an owed
// wake.
func TestMailWithoutAQuietTurnIsNotBehindOne(t *testing.T) {
	t.Parallel()
	e := newOwedEnv(t, nil)
	e.mail(t, e.peer.ID, "", "to a working session", time.Hour)
	if row := e.wantQuiet(t, "a working session with old mail"); row.Activity != domain.ActivityWorking {
		t.Fatalf("got %s %q, want working", row.Activity, row.Reason)
	}
	e.park(t)
	e.parkedFor(time.Hour, 2*time.Hour)
	if row := e.row(t); e.sched.Stalled(e.run.ID, row.Activity) != domain.StallOwedWake {
		t.Fatalf("a resting session with old mail: %s %q stalled %q, want an owed wake", row.Activity, row.Reason, e.sched.Stalled(e.run.ID, row.Activity))
	}
}

// The stall ends with the turn's silence: when the turn shows progress the
// session works again, and when it ends the mail is owed a wake from then,
// not at once.
func TestAMessageBehindATurnEndsWithTheTurn(t *testing.T) {
	t.Parallel()
	t.Run("the turn shows progress", func(t *testing.T) {
		t.Parallel()
		e, _ := quietTurnEnv(t)
		oldest := e.mail(t, e.peer.ID, "", "waiting", time.Hour)
		e.wantBehindTurn(t, "mail behind a quiet turn", oldest.CreatedAt)
		if err := e.sched.ReportAgentState(t.Context(), e.run.ID, agentstatus.Report{State: agentstatus.Working, TurnStart: true}); err != nil {
			t.Fatal(err)
		}
		if row := e.wantQuiet(t, "the turn moving again"); row.Activity != domain.ActivityWorking {
			t.Fatalf("got %s %q, want working", row.Activity, row.Reason)
		}
	})
	t.Run("the turn ends", func(t *testing.T) {
		t.Parallel()
		e, _ := quietTurnEnv(t)
		oldest := e.mail(t, e.peer.ID, "", "waiting", time.Hour)
		e.wantBehindTurn(t, "mail behind a quiet turn", oldest.CreatedAt)
		sub := e.subscribe(t)
		if err := e.sched.ReportAgentState(t.Context(), e.run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the turn's end", func() bool {
			row, err := e.db.GetRun(t.Context(), e.run.ID)
			return err == nil && row.Reason == turnEndedReason
		})
		for drained := false; !drained; {
			select {
			case ev := <-sub.Events():
				if p, ok := ev.Payload.(events.RunStatusPayload); ok && ev.RunID == e.run.ID && p.Reason != turnEndedReason && (p.Activity == domain.ActivityNeedsYou || p.Stalled != "") {
					t.Fatalf("the turn's end published %s %q stalled %q", p.Activity, p.Reason, p.Stalled)
				}
			case <-time.After(200 * time.Millisecond):
				drained = true
			}
		}
		e.wantQuiet(t, "the moment the turn ended")
		e.parked(11 * time.Minute)
		if row := e.row(t); e.sched.Stalled(e.run.ID, row.Activity) != domain.StallOwedWake {
			t.Fatalf("eleven minutes after its end: %s %q, want an owed wake", row.Activity, row.Reason)
		}
	})
}

// A restart keeps the stall: same reason and status sequence.
func TestARestartKeepsAMessageBehindATurn(t *testing.T) {
	t.Parallel()
	e, _ := quietTurnEnv(t)
	oldest := e.mail(t, e.peer.ID, "", "waiting", time.Hour)
	before := e.wantBehindTurn(t, "mail behind a quiet turn", oldest.CreatedAt)
	// The restarted process cannot know how long the turn has been quiet;
	// it keeps the stall it finds.
	next := e.restarted(t)
	for range 2 {
		next.refreshActivities(t.Context())
		next.finishOverdueReports()
	}
	after, err := e.db.GetRun(t.Context(), e.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Activity != before.Activity || after.Reason != before.Reason || after.StatusSeq != before.StatusSeq ||
		next.Stalled(e.run.ID, after.Activity) != domain.StallMessageBehindTurn {
		t.Fatalf("after the restart: %s %q seq %d stalled %q, want %s %q seq %d", after.Activity, after.Reason, after.StatusSeq,
			next.Stalled(e.run.ID, after.Activity), before.Activity, before.Reason, before.StatusSeq)
	}
}

// An adopted Enhanced session replays the start notice of the turn it is
// still in. It says nothing new: the stall stands and is not announced
// again.
func TestARestartKeepsAMessageBehindATurnThroughItsStartNotice(t *testing.T) {
	t.Parallel()
	var prompts *queuedPrompts
	e := newOwedEnv(t, func(cfg *Config) {
		prompts = &queuedPrompts{Store: cfg.Store}
		cfg.Store = prompts
	})
	turn := time.Now().UTC().Add(-2 * time.Hour)
	start := agentstatus.Report{State: agentstatus.Working, TurnStart: true, StartedAt: turn}
	if err := e.sched.ReportAgentState(t.Context(), e.run.ID, start); err != nil {
		t.Fatal(err)
	}
	quietFor(t, e.testEnv)
	e.waitStoreStatus(t, e.run.ID, domain.RunNeedsAttention)
	e.parked(time.Hour)
	oldest := e.mail(t, e.peer.ID, "", "waiting", time.Hour)
	before := e.wantBehindTurn(t, "mail behind a quiet turn", oldest.CreatedAt)
	next := e.restarted(t)
	if err := next.ReportAgentState(t.Context(), e.run.ID, start); err != nil {
		t.Fatal(err)
	}
	next.refreshActivities(t.Context())
	after, err := e.db.GetRun(t.Context(), e.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.StatusSeq != before.StatusSeq || after.Reason != before.Reason {
		t.Fatalf("the parked turn's start notice replayed: %s %q seq %d, want %q seq %d still", after.Activity, after.Reason, after.StatusSeq, before.Reason, before.StatusSeq)
	}
}

// On an Enhanced session the agent's own queue says what waits behind its
// turn. A prompt the agent has taken still reads as queued in the store
// until its turn's first update: it is that turn's prompt, not one behind
// it, and interrupting the turn would cancel it.
func TestAnEnhancedTurnIsNotBehindItsOwnPrompt(t *testing.T) {
	t.Parallel()
	var prompts *queuedPrompts
	e, _ := newACPEnv(t, func(cfg *Config) {
		prompts = &queuedPrompts{Store: cfg.Store}
		cfg.Store = prompts
		cfg.FirstEventGrace = time.Hour
	})
	run := e.launchACP(t, acpmock.PromptWait)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	waitFor(t, "the turn to start", func() bool {
		l, ok := e.sched.Liveness(run.ID)
		return ok && l.Phase != domain.PhaseSetup && l.Phase != ""
	})
	quietFor(t, e)
	if row := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention); !strings.HasPrefix(row.Reason, stalledReasonPrefix) {
		t.Fatalf("got %s %q, want the quiet turn parked", row.Activity, row.Reason)
	}
	e.sched.mu.Lock()
	e.sched.runs[run.ID].parkedSince = time.Now().UTC().Add(-time.Hour)
	e.sched.mu.Unlock()
	prompts.since.Store(time.Now().UTC().Add(-31 * time.Minute).UnixNano())
	row := func() *domain.Run {
		t.Helper()
		e.sched.refreshActivities(t.Context())
		r, err := e.db.GetRun(t.Context(), run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := row(); r.NeedsAttention(false) || e.sched.Stalled(run.ID, r.Activity) != "" {
		t.Fatalf("the turn's own prompt, still marked queued: %s %q, want the quiet turn and no need", r.Activity, r.Reason)
	}
	// A second prompt does queue behind the turn, and is what the 30
	// minutes count from: the first one's mark says nothing of it.
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptWait}, false, nil); err != nil {
		t.Fatal(err)
	}
	park := func() {
		e.sched.mu.Lock()
		e.sched.runs[run.ID].parkedSince = time.Now().UTC().Add(-time.Hour)
		e.sched.mu.Unlock()
	}
	park()
	prompts.later.Store(time.Now().UTC().Add(-time.Minute).UnixNano())
	if r := row(); r.NeedsAttention(false) {
		t.Fatalf("a prompt queued a minute ago behind the quiet turn: %s %q, want no need yet", r.Activity, r.Reason)
	}
	park()
	prompts.later.Store(time.Now().UTC().Add(-31 * time.Minute).UnixNano())
	if r := row(); r.Activity != domain.ActivityNeedsYou || e.sched.Stalled(run.ID, r.Activity) != domain.StallMessageBehindTurn {
		t.Fatalf("a prompt queued behind the quiet turn: %s %q stalled %q, want needs-you by %q", r.Activity, r.Reason,
			e.sched.Stalled(run.ID, r.Activity), domain.StallMessageBehindTurn)
	}
}
