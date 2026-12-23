package scheduler

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// fakeWaits stands in for the run-wait condition store.
type fakeWaits struct {
	mu         sync.Mutex
	conditions []WaitCondition
	err        error
}

func (f *fakeWaits) RunWaits(context.Context, domain.RunID) ([]WaitCondition, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]WaitCondition(nil), f.conditions...), f.err
}

func (f *fakeWaits) set(err error, conditions ...WaitCondition) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.conditions, f.err = conditions, err
}

const (
	checksSpec = "pr:3xDevOps/Aether#582:checks"
	checksName = "a pull request's checks"
)

// checking is a pending condition read just now on a one-minute poll.
func checking(now time.Time) WaitCondition {
	return WaitCondition{Spec: checksSpec, Kind: protocol.WaitKindPRChecks, State: waitPending, Summary: "open, 3 checks running",
		LastCheckedAt: now, SourceCheckedAt: now, NextCheckAt: now.Add(time.Minute)}
}

func TestClassifyWaitByItsConditions(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 27, 2, 0, 0, 0, time.UTC)
	fresh := checking(now.Add(-30 * time.Second))
	stale := checking(now.Add(-5 * time.Minute))
	failing := checking(now.Add(-20 * time.Second))
	failing.SourceCheckedAt = now.Add(-10 * time.Minute)
	failing.ConsecutiveFailures, failing.LastError = 3, "gh: API rate limit exceeded"
	never := WaitCondition{Spec: checksSpec, Kind: protocol.WaitKindPRChecks, State: waitPending, LastError: "gh: Could not resolve to a PullRequest"}
	resolved := func(state string, ago time.Duration) WaitCondition {
		c := checking(now.Add(-ago))
		c.State, c.Summary, c.ResolvedAt = state, "merged", now.Add(-ago)
		return c
	}
	errored := resolved("error", time.Minute)
	errored.LastError = "gh: pull request 582 not found"
	lost := resolved("error", 10*time.Minute)
	lost.LastError = "gh: pull request 582 not found"
	undelivered := resolved(waitResolved, 10*time.Minute)
	undelivered.LastDeliveryError = "coord: inbox write: disk full"
	delivered := resolved(waitResolved, 10*time.Minute)
	delivered.DeliveredAt = now.Add(-9 * time.Minute)
	expired := resolved("expired", 10*time.Minute)
	expired.DeliveredAt = now.Add(-9 * time.Minute)
	cancelled := fresh
	unread := failing
	unread.SourceCheckedAt = now.Add(-61 * time.Minute)
	neverOld := WaitCondition{Spec: checksSpec, Kind: protocol.WaitKindPRChecks, State: waitPending, CreatedAt: now.Add(-61 * time.Minute)}
	never.CreatedAt = now.Add(-time.Minute)
	cancelled.State = waitCancelled

	cases := []struct {
		name       string
		conditions []WaitCondition
		kind       domain.WaitEvidence
		detail     string
		err        string
		stranded   string
		verified   bool
	}{
		{name: "no condition", kind: domain.WaitUnverified},
		{name: "only cancelled", conditions: []WaitCondition{cancelled}, kind: domain.WaitUnverified},
		{name: "fresh", conditions: []WaitCondition{fresh}, kind: domain.WaitCondition, detail: checksName + ": open, 3 checks running", verified: true},
		{name: "stale read claims nothing live", conditions: []WaitCondition{stale}, kind: domain.WaitSourceUnknown,
			detail: checksName + ": status unknown", verified: true},
		{name: "failing read", conditions: []WaitCondition{failing}, kind: domain.WaitSourceUnknown,
			detail: checksName + ": status unknown", err: "gh: API rate limit exceeded", verified: true},
		{name: "never read", conditions: []WaitCondition{never}, kind: domain.WaitSourceUnknown,
			detail: checksName + ": status never read", err: "gh: Could not resolve to a PullRequest"},
		{name: "fresh and stale", conditions: []WaitCondition{fresh, stale}, kind: domain.WaitSourceUnknown,
			detail: checksName + ": open, 3 checks running; " + checksName + ": status unknown", verified: true},
		{name: "resolved, waking", conditions: []WaitCondition{resolved(waitResolved, time.Minute)}, kind: domain.WaitCondition,
			detail: checksName + ": resolved, waking the agent (merged)", verified: true},
		{name: "errored, waking", conditions: []WaitCondition{errored}, kind: domain.WaitFault,
			detail: checksName + ": error, waking the agent (merged)", err: "gh: pull request 582 not found", verified: true},
		{name: "delivered", conditions: []WaitCondition{delivered}, kind: domain.WaitUnverified},
		{name: "expired and told", conditions: []WaitCondition{expired}, kind: domain.WaitUnverified},
		{name: "wake undelivered", conditions: []WaitCondition{undelivered}, kind: domain.WaitFault,
			detail:   checksName + " resolved, but the agent was not woken (merged)",
			err:      "coord: inbox write: disk full",
			stranded: checksName + " resolved, but the agent was not woken", verified: true},
		{name: "wake undelivered while a read condition is pending", conditions: []WaitCondition{undelivered, fresh}, kind: domain.WaitFault,
			detail:   checksName + " resolved, but the agent was not woken (merged); " + checksName + ": open, 3 checks running",
			err:      "coord: inbox write: disk full",
			stranded: checksName + " resolved, but the agent was not woken", verified: true},
		{name: "wake undelivered while a failing read is retried", conditions: []WaitCondition{failing, undelivered}, kind: domain.WaitFault,
			detail:   checksName + ": status unknown; " + checksName + " resolved, but the agent was not woken (merged)",
			err:      "coord: inbox write: disk full",
			stranded: checksName + " resolved, but the agent was not woken", verified: true},
		{name: "unread while another wake is on its way", conditions: []WaitCondition{unread, resolved(waitResolved, time.Minute)}, kind: domain.WaitFault,
			detail: "cannot read " + checksName + " for over 1h, so the agent will not be woken; " + checksName + ": resolved, waking the agent (merged)",
			err:    "gh: API rate limit exceeded", verified: true},
		{name: "target lost, never told", conditions: []WaitCondition{lost}, kind: domain.WaitFault,
			detail: checksName + " errored, but the agent was not woken (merged)", err: "gh: pull request 582 not found",
			stranded: checksName + " errored, but the agent was not woken", verified: true},
		{name: "unread for an hour", conditions: []WaitCondition{unread}, kind: domain.WaitFault,
			detail: "cannot read " + checksName + " for over 1h, so the agent will not be woken", err: "gh: API rate limit exceeded",
			stranded: "cannot read " + checksName + " for over 1h, so the agent will not be woken", verified: true},
		{name: "never read for an hour", conditions: []WaitCondition{neverOld}, kind: domain.WaitFault,
			detail:   "cannot read " + checksName + " for over 1h, so the agent will not be woken",
			stranded: "cannot read " + checksName + " for over 1h, so the agent will not be woken"},
	}
	for _, tc := range cases {
		wait, stranded, _ := classifyWait(tc.conditions, time.Time{}, now)
		if wait.Kind != tc.kind || wait.Detail != tc.detail || wait.Error != tc.err || stranded != tc.stranded || (wait.VerifiedAt != nil) != tc.verified {
			t.Errorf("%s: got %+v stranded %q, want %s %q error %q stranded %q verified %v", tc.name, wait, stranded, tc.kind, tc.detail, tc.err, tc.stranded, tc.verified)
		}
	}
}

// A condition that left pending before the current turn started was acted
// on, by the agent or by the member who messaged it instead, so it neither
// backs nor breaks a wait reported since.
func TestAnEarlierTurnsConditionBacksNoWait(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 27, 2, 0, 0, 0, time.UTC)
	turn := now.Add(-20 * time.Minute)
	woke := checking(now.Add(-30 * time.Minute))
	woke.State, woke.ResolvedAt, woke.DeliveredAt = waitResolved, now.Add(-25*time.Minute), now.Add(-24*time.Minute)
	stranded := checking(now.Add(-30 * time.Minute))
	stranded.State, stranded.ResolvedAt = waitResolved, now.Add(-25*time.Minute)
	for name, conditions := range map[string][]WaitCondition{"woke the agent": {woke}, "never delivered": {stranded}} {
		if wait, broken, _ := classifyWait(conditions, turn, now); wait.Kind != domain.WaitUnverified || broken != "" {
			t.Errorf("%s before the turn: got %+v stranded %q, want unverified", name, wait, broken)
		}
	}
	pending := checking(now.Add(-30 * time.Second))
	pending.CreatedAt = now.Add(-time.Hour)
	if wait, _, _ := classifyWait([]WaitCondition{pending, stranded}, turn, now); wait.Kind != domain.WaitCondition {
		t.Errorf("a condition still pending from an earlier turn: got %+v, want condition", wait)
	}
}

// A condition whose wake was delivered, even inside the agent's own
// report so that no later turn starts, leaves the run waiting on its agent:
// only another pending condition or a wake still on its way backs the wait.
func TestADeliveredWakeBacksNoWait(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 27, 2, 0, 0, 0, time.UTC)
	turn := now.Add(-20 * time.Minute)
	returned := checking(now.Add(-10 * time.Minute))
	returned.State, returned.Summary = waitResolved, "merged"
	returned.ResolvedAt, returned.DeliveredAt = now.Add(-10*time.Minute), now.Add(-10*time.Minute)
	if wait, stranded, _ := classifyWait([]WaitCondition{returned}, turn, now); wait.Kind != domain.WaitUnverified || stranded != "" {
		t.Errorf("returned in the report: got %+v stranded %q, want unverified", wait, stranded)
	}
	pending := checking(now.Add(-30 * time.Second))
	if wait, stranded, _ := classifyWait([]WaitCondition{returned, pending}, turn, now); wait.Kind != domain.WaitCondition ||
		wait.Detail != checksName+": open, 3 checks running" || stranded != "" {
		t.Errorf("delivered beside a pending condition: got %+v stranded %q, want condition on the pending one", wait, stranded)
	}
	told := returned
	told.State, told.LastError = "error", "gh: pull request 582 not found"
	inFlight := checking(now.Add(-time.Minute))
	inFlight.State, inFlight.Summary, inFlight.ResolvedAt = waitResolved, "merged", now.Add(-time.Minute)
	if wait, stranded, _ := classifyWait([]WaitCondition{told, inFlight}, turn, now); wait.Kind != domain.WaitCondition ||
		wait.Detail != checksName+": resolved, waking the agent (merged)" || wait.Error != "" || stranded != "" {
		t.Errorf("a wake in flight: got %+v stranded %q, want condition, waking the agent", wait, stranded)
	}
	wantStranded := checksName + " resolved, but the agent was not woken"
	if wait, stranded, _ := classifyWait([]WaitCondition{told, inFlight}, turn, now.Add(wakeGrace)); wait.Kind != domain.WaitFault || stranded != wantStranded {
		t.Errorf("a wake undelivered past its grace: got %+v stranded %q, want fault stranded %q", wait, stranded, wantStranded)
	}
}

func TestAConditionDecidesWhatAReportedWaitShows(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.WaitConditions = waits
		cfg.StallThreshold = time.Hour
	})
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	seq := row.StatusSeq
	sub := e.subscribe(t)
	expect := func(what string, activity domain.RunActivity, cause events.RunStatusCause, reason string, kind domain.WaitEvidence) events.RunStatusPayload {
		t.Helper()
		p := nextActivity(t, sub, run.ID, &seq)
		got := domain.WaitEvidence("")
		if p.Wait != nil {
			got = p.Wait.Kind
		}
		if p.Activity != activity || p.Cause != cause || p.Reason != reason || got != kind {
			t.Fatalf("%s: published %s by %s %q wait %q, want %s by %s %q wait %q", what, p.Activity, p.Cause, p.Reason, got, activity, cause, reason, kind)
		}
		stored := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
		if stored.NeedsAttention(false) != (activity == domain.ActivityNeedsYou) {
			t.Fatalf("%s: stored %s %q needs attention = %v", what, stored.Activity, stored.Reason, stored.NeedsAttention(false))
		}
		return p
	}

	waits.set(nil, checking(time.Now()))
	if err = e.sched.ReportWaiting(ctx, run.ID, "wait-ci", protocol.CoordWaitingForCI, "CI on #582", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	p := expect("waiting for CI with a checked condition", domain.ActivityWaitingCI, events.CauseReport, "CI on #582", domain.WaitCondition)
	if p.Wait.VerifiedAt == nil || !strings.Contains(p.Wait.Text(time.Now()), "open, 3 checks running (checked just now)") {
		t.Fatalf("wait %+v reads %q", p.Wait, p.Wait.Text(time.Now()))
	}

	quietFor(t, e)
	e.sched.refreshActivities(ctx)
	expectNoStatusEvent(t, sub, run.ID, "a checked CI wait past three stall thresholds")
	if got := e.sched.Wait(run.ID, domain.ActivityWaitingCI); got == nil || got.Kind != domain.WaitCondition {
		t.Fatalf("Wait = %+v after the quiet spell, want condition", got)
	}

	stale := checking(time.Now().Add(-10 * time.Minute))
	stale.LastError = "gh: API rate limit exceeded"
	waits.set(nil, stale)
	if err = e.sched.WaitChanged(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	p = expect("the source unreadable", domain.ActivityWaitingCI, events.CauseReport, "CI on #582", domain.WaitSourceUnknown)
	if text := p.Wait.Text(time.Now()); strings.Contains(text, "running") || !strings.HasSuffix(text, ": gh: API rate limit exceeded") {
		t.Fatalf("unknown source reads %q", text)
	}
	quietFor(t, e)
	expectNoStatusEvent(t, sub, run.ID, "an unknown source past three stall thresholds")

	stuck := checking(time.Now().Add(-10 * time.Minute))
	stuck.State, stuck.ResolvedAt, stuck.LastDeliveryError = waitResolved, time.Now().Add(-6*time.Minute), "coord: inbox write: disk full"
	waits.set(nil, stuck)
	e.sched.refreshActivities(ctx)
	broken := waitBrokenReasonPrefix + checksName + " resolved, but the agent was not woken"
	p = expect("the wake undelivered past its grace", domain.ActivityNeedsYou, events.CauseWaitFault, broken, domain.WaitFault)
	if p.Wait.Error != "coord: inbox write: disk full" {
		t.Fatalf("fault error = %q", p.Wait.Error)
	}
	e.sched.refreshActivities(ctx)
	expectNoStatusEvent(t, sub, run.ID, "refreshing a broken wait")

	reboot := e.newScheduler(t, e.rt, newFakePTY())
	startScheduler(t, reboot)
	waitFor(t, "the broken wait recovered", func() bool {
		return reboot.Cause(run.ID, domain.ActivityNeedsYou) == events.CauseWaitFault &&
			reboot.Wait(run.ID, domain.ActivityNeedsYou) != nil
	})
	// Recovery may publish the state it re-derived; skip what it wrote.
	row, err = e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for drained := false; !drained; {
		select {
		case <-sub.Events():
		case <-time.After(100 * time.Millisecond):
			drained = true
		}
	}
	seq = row.StatusSeq

	stuck.DeliveredAt = time.Now()
	waits.set(nil, stuck)
	if err = reboot.WaitChanged(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	expect("the wake delivered", domain.ActivityWaitingCI, events.CauseReport, "CI on #582", domain.WaitUnverified)
}

// A condition that resolved inside the agent's own report is delivered
// with it and starts no turn; if the agent then ends its turn, the wait
// goes stale like one with no condition instead of showing forever.
func TestAWaitOnAConditionReturnedInTheReportGoesStale(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.WaitConditions = waits
		cfg.StallThreshold = time.Hour
	})
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	seq := row.StatusSeq
	sub := e.subscribe(t)
	returned := checking(time.Now())
	returned.State, returned.Summary, returned.ResolvedAt, returned.DeliveredAt = waitResolved, "merged", time.Now(), time.Now()
	waits.set(nil, returned)
	if err = e.sched.ReportWaiting(ctx, run.ID, "wait-ci", protocol.CoordWaitingForCI, "CI on #582", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	p := nextActivity(t, sub, run.ID, &seq)
	if p.Activity != domain.ActivityWaitingCI || p.Wait == nil || p.Wait.Kind != domain.WaitUnverified {
		t.Fatalf("published %s wait %+v, want waiting for CI unverified", p.Activity, p.Wait)
	}
	quietFor(t, e)
	p = nextActivity(t, sub, run.ID, &seq)
	if p.Cause != events.CauseWaitExpired || p.Activity == domain.ActivityNeedsYou {
		t.Fatalf("the wait went %s by %s %q, want it stale", p.Activity, p.Cause, p.Reason)
	}
}

// The reason a broken wait shows names its stranded conditions in one
// order, whatever order the store returns them in, so one need is
// announced once.
func TestAStrandedReasonIgnoresTheStoresOrder(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 27, 2, 0, 0, 0, time.UTC)
	lost := checking(now.Add(-10 * time.Minute))
	lost.Spec, lost.State, lost.ResolvedAt = "pr:o/b#2:checks", waitResolved, now.Add(-10*time.Minute)
	unread := checking(now.Add(-2 * time.Hour))
	unread.Spec, unread.LastError = "pr:o/a#1:checks", "gh: API rate limit exceeded"
	_, forward, _ := classifyWait([]WaitCondition{lost, unread}, time.Time{}, now)
	_, backward, _ := classifyWait([]WaitCondition{unread, lost}, time.Time{}, now)
	if forward == "" || forward != backward {
		t.Fatalf("stranded reads %q one way and %q the other", forward, backward)
	}
}

// A stranded condition does not need a member while a live swarm can still
// wake the agent: the wait shows its fault quietly, and needs a member only
// once the swarm ends.
func TestALiveSwarmKeepsAStrandedWaitQuiet(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	var children *childStore
	e := newReportingEnv(t, func(cfg *Config) {
		children = &childStore{Store: cfg.Store}
		cfg.Store = children
		cfg.WaitConditions = waits
		cfg.StallThreshold = time.Hour
	})
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	children.workers.Store(1)
	stuck := checking(time.Now().Add(-time.Hour))
	stuck.State, stuck.ResolvedAt = waitResolved, time.Now().Add(-time.Hour)
	waits.set(nil, stuck)
	if err := e.sched.ReportWaiting(ctx, run.ID, "wait-agents", "", "two workers", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the quiet fault", func() bool {
		got := e.sched.Wait(run.ID, domain.ActivityWaitingAgents)
		return got != nil && got.Kind == domain.WaitFault
	})
	e.sched.refreshActivities(ctx)
	if row := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention); row.NeedsAttention(false) {
		t.Fatalf("a stranded wait with a live swarm shows %s %q", row.Activity, row.Reason)
	}

	children.workers.Store(0)
	e.sched.refreshActivities(ctx)
	waitFor(t, "the broken wait", func() bool { return e.sched.Cause(run.ID, domain.ActivityNeedsYou) == events.CauseWaitFault })
}

// One failed read of the condition store long after the wait was reported
// does not break it: the hour runs from the first failure of a streak, and
// a read that succeeds starts it over.
func TestAConditionStoreBreaksTheWaitOnlyAfterAnHourOfFailures(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.WaitConditions = waits
		cfg.StallThreshold = time.Hour
	})
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	waits.set(nil, checking(time.Now()))
	if err := e.sched.ReportWaiting(ctx, run.ID, "wait-ci", protocol.CoordWaitingForCI, "CI on #582", time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	// age moves the start of the failing streak back by d.
	age := func(d time.Duration) {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		entry := e.sched.runs[run.ID]
		entry.waitsFailingSince = entry.waitsFailingSince.Add(-d)
	}
	judged := func(what string, kind domain.WaitEvidence, broken bool) {
		t.Helper()
		e.sched.refreshActivities(ctx)
		if broken {
			waitFor(t, what, func() bool { return e.sched.Cause(run.ID, domain.ActivityNeedsYou) == events.CauseWaitFault })
			return
		}
		if got := e.sched.Wait(run.ID, domain.ActivityWaitingCI); got == nil || got.Kind != kind {
			t.Fatalf("%s: Wait = %+v, want %s and quiet", what, got, kind)
		}
	}
	judged("a checked wait", domain.WaitCondition, false)

	waits.set(errors.New("database is locked"))
	judged("the first failed read, two hours after the report", domain.WaitSourceUnknown, false)
	age(59 * time.Minute)
	judged("59 minutes of failures", domain.WaitSourceUnknown, false)

	waits.set(nil, checking(time.Now()))
	judged("a read that succeeds", domain.WaitCondition, false)
	waits.set(errors.New("database is locked"))
	judged("a new failure", domain.WaitSourceUnknown, false)
	age(2 * time.Minute)
	judged("two minutes into the new streak", domain.WaitSourceUnknown, false)

	age(time.Hour)
	judged("an hour of failures", domain.WaitFault, true)
	row := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if want := waitBrokenReasonPrefix + "cannot read this session's wait conditions for over 1h, so the agent will not be woken"; row.Reason != want {
		t.Fatalf("reason = %q, want %q", row.Reason, want)
	}
	if got := e.sched.Wait(run.ID, domain.ActivityNeedsYou); got == nil || got.Kind != domain.WaitFault || !strings.Contains(got.Error, "database is locked") {
		t.Fatalf("Wait = %+v, want a fault with the store's error", got)
	}
}

// Background tasks the run holds can still wake the agent, so a stranded
// wait stays quiet while they run and needs a member once they end.
func TestHeldTasksKeepAStrandedWaitQuiet(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.WaitConditions = waits
		cfg.StallThreshold = time.Hour
	})
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if err := e.sched.ReportWaiting(ctx, run.ID, "wait-agents", "", "two subagents", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	// hold sets the background tasks the parked run holds, as an Enhanced
	// session between turns reports them.
	hold := func(report agentstatus.Report) {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		e.sched.runs[run.ID].agentReport = report
	}
	hold(agentstatus.Report{State: agentstatus.Working, Reason: agentstatus.BackgroundReason(2)})
	stuck := checking(time.Now().Add(-time.Hour))
	stuck.State, stuck.ResolvedAt = waitResolved, time.Now().Add(-time.Hour)
	waits.set(nil, stuck)
	e.sched.refreshActivities(ctx)
	if got := e.sched.Wait(run.ID, domain.ActivityWaitingAgents); got == nil || got.Kind != domain.WaitFault {
		t.Fatalf("Wait = %+v while tasks are held, want a quiet fault", got)
	}
	if row := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention); row.NeedsAttention(false) {
		t.Fatalf("a stranded wait with held tasks shows %s %q", row.Activity, row.Reason)
	}

	hold(agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle})
	e.sched.refreshActivities(ctx)
	waitFor(t, "the broken wait", func() bool { return e.sched.Cause(run.ID, domain.ActivityNeedsYou) == events.CauseWaitFault })
}

// A checked wait's verified time reaches subscribers as its source is read
// again, at most once a minute, without moving the run's standing.
func TestANewerSourceReadIsPublished(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.WaitConditions = waits
		cfg.StallThreshold = time.Hour
	})
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	start := time.Now()
	waits.set(nil, checking(start.Add(-110*time.Second)))
	if err := e.sched.ReportWaiting(ctx, run.ID, "wait-ci", protocol.CoordWaitingForCI, "CI on #582", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the checked wait", func() bool { return e.sched.Wait(run.ID, domain.ActivityWaitingCI) != nil })
	before := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	seq := before.StatusSeq
	sub := e.subscribe(t)

	for _, ago := range []time.Duration{100 * time.Second, 90 * time.Second} {
		waits.set(nil, checking(start.Add(-ago)))
		e.sched.refreshActivities(ctx)
	}
	expectNoStatusEvent(t, sub, run.ID, "reads within a minute of the shown one")

	waits.set(nil, checking(start))
	e.sched.refreshActivities(ctx)
	p := nextActivity(t, sub, run.ID, &seq)
	if p.Wait == nil || p.Wait.VerifiedAt == nil || !p.Wait.VerifiedAt.Equal(start) || p.Reason != "CI on #582" || !p.Reread {
		t.Fatalf("published %q wait %+v reread %t, want a reread at %s", p.Reason, p.Wait, p.Reread, start)
	}
	after := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if after.NeedKey() != before.NeedKey() {
		t.Fatalf("NeedKey moved from %q to %q", before.NeedKey(), after.NeedKey())
	}
}

// A member's message is the remedy a broken wait asks for: the turn it
// starts leaves the stranded condition behind, so the next wait the agent
// reports is judged without it.
func TestAMessageClearsABrokenWait(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.WaitConditions = waits
		cfg.StallThreshold = time.Hour
	})
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	stuck := checking(time.Now().Add(-time.Hour))
	stuck.State, stuck.ResolvedAt = waitResolved, time.Now().Add(-time.Hour)
	waits.set(nil, stuck)
	wait := func() {
		t.Helper()
		if err := e.sched.ReportWaiting(ctx, run.ID, "wait-ci-"+time.Now().String(), protocol.CoordWaitingForCI, "CI on #582", time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
			t.Fatal(err)
		}
	}
	wait()
	waitFor(t, "the broken wait", func() bool { return e.sched.Cause(run.ID, domain.ActivityNeedsYou) == events.CauseWaitFault })

	if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Working, TurnStart: true}); err != nil {
		t.Fatal(err)
	}
	wait()
	waitFor(t, "the next wait", func() bool {
		got := e.sched.Wait(run.ID, domain.ActivityWaitingCI)
		return got != nil && got.Kind == domain.WaitUnverified
	})
}

// A wait with no condition keeps today's expiry; one whose conditions
// cannot be read never expires as if it had none.
func TestOnlyAnUnverifiedWaitGoesStale(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.WaitConditions = waits
		cfg.StallThreshold = time.Hour
	})
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	seq := row.StatusSeq
	sub := e.subscribe(t)
	waits.set(errors.New("database is locked"))
	if err = e.sched.ReportWaiting(ctx, run.ID, "wait-agents", "", "two workers", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	p := nextActivity(t, sub, run.ID, &seq)
	if p.Activity != domain.ActivityWaitingAgents || p.Wait == nil || p.Wait.Kind != domain.WaitSourceUnknown ||
		!strings.Contains(p.Wait.Error, "database is locked") {
		t.Fatalf("published %s wait %+v", p.Activity, p.Wait)
	}
	quietFor(t, e)
	expectNoStatusEvent(t, sub, run.ID, "a wait whose conditions cannot be read")

	waits.set(nil)
	e.sched.refreshActivities(ctx)
	p = nextActivity(t, sub, run.ID, &seq)
	if p.Wait == nil || p.Wait.Kind != domain.WaitUnverified {
		t.Fatalf("published wait %+v, want unverified", p.Wait)
	}
	quietFor(t, e)
	p = nextActivity(t, sub, run.ID, &seq)
	if p.Activity != domain.ActivityWaiting || p.Cause != events.CauseWaitExpired || p.Wait != nil {
		t.Fatalf("an unverified wait went stale as %s by %s wait %+v", p.Activity, p.Cause, p.Wait)
	}
}

// A paused run is judged again on resume; a run that is not live never is.
func TestAPausedOrEndedRunHasNoWait(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.WaitConditions = waits
		cfg.StallThreshold = time.Hour
	})
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	stuck := checking(time.Now().Add(-time.Hour))
	stuck.State, stuck.ResolvedAt = waitResolved, time.Now().Add(-time.Hour)
	waits.set(nil, stuck)
	if err := e.sched.ReportWaiting(ctx, run.ID, "wait-ci", protocol.CoordWaitingForCI, "CI on #582", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the broken wait", func() bool { return e.sched.Cause(run.ID, domain.ActivityNeedsYou) == events.CauseWaitFault })

	if err := e.sched.Pause(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.sched.refreshActivities(ctx)
	if row := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention); row.Activity != domain.ActivityWaitingCI || row.NeedsAttention(true) {
		t.Fatalf("paused session shows %s %q", row.Activity, row.Reason)
	}
	if got := e.sched.Wait(run.ID, domain.ActivityWaitingCI); got != nil {
		t.Fatalf("paused session has wait %+v", got)
	}
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.sched.refreshActivities(ctx)
	waitFor(t, "the broken wait after resume", func() bool { return e.sched.Cause(run.ID, domain.ActivityNeedsYou) == events.CauseWaitFault })

	if err := e.sched.Kill(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	for _, activity := range []domain.RunActivity{"", domain.ActivityNeedsYou, domain.ActivityWaitingCI} {
		if got := e.sched.Wait(run.ID, activity); got != nil {
			t.Fatalf("ended session has wait %+v", got)
		}
	}
}

// Condition events race the stall sweep and the poll's refresh; the
// derived state must stay consistent under -race.
func TestConditionEventsRaceTheStallSweep(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.WaitConditions = waits
		cfg.StallThreshold = 10 * time.Millisecond
	})
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	waits.set(nil, checking(time.Now()))
	if err := e.sched.ReportWaiting(ctx, run.ID, "wait-ci", protocol.CoordWaitingForCI, "CI on #582", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for j := range 25 {
				switch (i + j) % 4 {
				case 0:
					waits.set(nil, checking(time.Now()))
					_ = e.sched.WaitChanged(ctx, run.ID)
				case 1:
					stale := checking(time.Now().Add(-time.Hour))
					stale.ConsecutiveFailures = 2
					waits.set(nil, stale)
					_ = e.sched.WaitChanged(ctx, run.ID)
				case 2:
					e.sched.checkStalls(ctx)
				default:
					e.sched.refreshActivities(ctx)
					_ = e.sched.Wait(run.ID, domain.ActivityWaitingCI)
				}
			}
		})
	}
	wg.Wait()
	waits.set(nil, checking(time.Now()))
	e.sched.checkStalls(ctx)
	e.sched.refreshActivities(ctx)
	row := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if row.Activity != domain.ActivityWaitingCI || row.Reason != "CI on #582" {
		t.Fatalf("after the race the session shows %s %q", row.Activity, row.Reason)
	}
	if got := e.sched.Wait(run.ID, domain.ActivityWaitingCI); got == nil || got.Kind != domain.WaitCondition {
		t.Fatalf("after the race Wait = %+v", got)
	}
}

// A merged wait whose pull request has been able to merge and not queued
// for thirty minutes is stalled: its source is read and healthy, and nothing
// will move it. A minute less, a queued one and a condition that is merely
// pending are a healthy wait.
func TestAPullRequestReadyAndNotQueuedStallsItsWait(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)
	merged := func(ready time.Duration) WaitCondition {
		c := checking(now.Add(-30 * time.Second))
		c.Spec = "pr:acme/app#7:merged"
		if ready > 0 {
			c.ReadySince = now.Add(-ready)
		}
		return c
	}
	text := readyNotQueued
	second := merged(time.Hour)
	second.Spec = "pr:acme/app#8:merged"
	for _, tc := range []struct {
		name       string
		conditions []WaitCondition
		kind       domain.WaitEvidence
		stranded   string
		stall      domain.Stall
	}{
		{"pending, not ready", []WaitCondition{merged(0)}, domain.WaitCondition, "", ""},
		{"ready for 29 minutes", []WaitCondition{merged(29 * time.Minute)}, domain.WaitCondition, "", ""},
		{"ready for 30 minutes", []WaitCondition{merged(30 * time.Minute)}, domain.WaitCondition, text, domain.StallReadyNotQueued},
		{"ready for hours", []WaitCondition{merged(5 * time.Hour)}, domain.WaitCondition, text, domain.StallReadyNotQueued},
		// One reason however many pull requests stand ready, so ending one
		// wait announces nothing new.
		{"two ready pull requests", []WaitCondition{merged(time.Hour), second}, domain.WaitCondition, text, domain.StallReadyNotQueued},
		// With something else that can wake it the wait is healthy, and
		// shows no fault.
		{"beside a condition that can still wake it", []WaitCondition{merged(time.Hour), checking(now.Add(-30 * time.Second))}, domain.WaitCondition, "", ""},
	} {
		wait, stranded, stall := classifyWait(tc.conditions, time.Time{}, now)
		if wait.Kind != tc.kind || stranded != tc.stranded || stall != tc.stall {
			t.Errorf("%s: kind %s stranded %q stall %q, want %s %q %q", tc.name, wait.Kind, stranded, stall, tc.kind, tc.stranded, tc.stall)
		}
	}
	// One read that fails keeps the last observation, and the stall with it.
	failing := merged(time.Hour)
	failing.SourceCheckedAt, failing.LastError, failing.ConsecutiveFailures = now.Add(-6*time.Minute), "gh: 502 Bad Gateway", 1
	if _, stranded, stall := classifyWait([]WaitCondition{failing}, time.Time{}, now); stranded != text || stall != domain.StallReadyNotQueued {
		t.Errorf("a failed read: stranded %q stall %q, want the stall kept", stranded, stall)
	}
	// A source that stopped being read is no proof the pull request still
	// stands ready: that is the broken wait it always was, by its own rule.
	stale := merged(time.Hour)
	stale.SourceCheckedAt, stale.LastError, stale.ConsecutiveFailures = now.Add(-2*time.Hour), "gh: API rate limit exceeded", 3
	if _, stranded, stall := classifyWait([]WaitCondition{stale}, time.Time{}, now); stall != "" || !strings.Contains(stranded, "cannot read") {
		t.Errorf("an unread source: stranded %q stall %q, want the unread-source fault and no stall", stranded, stall)
	}
}

// The session shows it: Needs you with the rule's name, once, and back to
// its wait when someone queues the pull request.
func TestASessionWaitingOnAReadyPullRequestNeedsYou(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	var children *childStore
	e := newReportingEnv(t, func(cfg *Config) {
		children = &childStore{Store: cfg.Store}
		cfg.Store = children
		cfg.WaitConditions = waits
		cfg.StallThreshold = time.Hour
	})
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	pending := func(ready time.Duration) WaitCondition {
		c := checking(time.Now())
		c.Spec, c.QueueCheckedAt = "pr:acme/app#7:merged", c.SourceCheckedAt
		if ready > 0 {
			c.ReadySince = time.Now().Add(-ready)
		}
		return c
	}
	waits.set(nil, pending(0))
	if err := e.sched.ReportWaiting(ctx, run.ID, "wait-merge", protocol.CoordWaitingForCI, "the merge of #7", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	row := func() *domain.Run {
		t.Helper()
		e.sched.refreshActivities(ctx)
		r, err := e.db.GetRun(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if r := row(); r.Activity != domain.ActivityWaitingCI || r.NeedsAttention(false) {
		t.Fatalf("a pending merge: %s %q, want waiting for CI", r.Activity, r.Reason)
	}
	waits.set(nil, pending(29*time.Minute))
	if r := row(); r.NeedsAttention(false) {
		t.Fatalf("ready for 29 minutes: %s %q, want waiting still", r.Activity, r.Reason)
	}
	// A live subsession could still queue it.
	children.workers.Store(1)
	waits.set(nil, pending(time.Hour))
	if r := row(); r.NeedsAttention(false) {
		t.Fatalf("ready for an hour with a live subsession: %s %q, want waiting still", r.Activity, r.Reason)
	}
	children.workers.Store(0)
	// A stall begins on fresh evidence only: not while the pull request's
	// reads fail, and not while its queue has gone unread.
	for what, stale := range map[string]func(*WaitCondition){
		"a failing read":  func(c *WaitCondition) { c.LastError, c.ConsecutiveFailures = "gh: 502 Bad Gateway", 1 },
		"an unread queue": func(c *WaitCondition) { c.QueueCheckedAt = c.QueueCheckedAt.Add(-time.Hour) },
		"no read since the 30 minutes passed": func(c *WaitCondition) {
			*c = checking(time.Now().Add(-90 * time.Second))
			c.Spec, c.QueueCheckedAt, c.ReadySince = "pr:acme/app#7:merged", c.SourceCheckedAt, c.SourceCheckedAt.Add(-29*time.Minute)
		},
	} {
		c := pending(time.Hour)
		stale(&c)
		waits.set(nil, c)
		if r := row(); r.NeedsAttention(false) {
			t.Fatalf("ready for an hour by old evidence (%s): %s %q, want waiting still", what, r.Activity, r.Reason)
		}
	}
	waits.set(nil, pending(time.Hour))
	stalled := row()
	want := waitBrokenReasonPrefix + readyNotQueued
	if stalled.Activity != domain.ActivityNeedsYou || stalled.Reason != want || e.sched.Stalled(run.ID, stalled.Activity) != domain.StallReadyNotQueued ||
		e.sched.Cause(run.ID, stalled.Activity) != events.CauseWaitFault {
		t.Fatalf("ready for an hour: %s %q stalled %q, want needs-you %q stalled %q", stalled.Activity, stalled.Reason,
			e.sched.Stalled(run.ID, stalled.Activity), want, domain.StallReadyNotQueued)
	}
	if got := e.sched.Wait(run.ID, stalled.Activity); got != nil {
		t.Fatalf("the stalled session shows the wait %+v, which every source read would publish again", got)
	}
	// Its source is read again every few minutes, and one read fails: the
	// same stall, with nothing published.
	sub := e.subscribe(t)
	later := pending(2 * time.Hour)
	later.SourceCheckedAt, later.LastCheckedAt, later.NextCheckAt = later.SourceCheckedAt.Add(5*time.Minute), later.LastCheckedAt.Add(5*time.Minute), later.NextCheckAt.Add(5*time.Minute)
	later.QueueCheckedAt = later.SourceCheckedAt
	failed := later
	failed.LastError, failed.ConsecutiveFailures = "gh: 502 Bad Gateway", 1
	blind := later
	blind.QueueCheckedAt = blind.QueueCheckedAt.Add(-40 * time.Minute)
	for _, read := range []WaitCondition{later, failed, blind, later} {
		waits.set(nil, read)
		e.sched.refreshActivities(ctx)
		expectNoStatusEvent(t, sub, run.ID, "a later read of the same stall")
	}
	// Nor by a read of the conditions that fails.
	waits.set(errors.New("store: database is locked"), later)
	e.sched.refreshActivities(ctx)
	expectNoStatusEvent(t, sub, run.ID, "the conditions unreadable for a moment")
	waits.set(nil, later)
	if r := row(); r.StatusSeq != stalled.StatusSeq || r.Reason != stalled.Reason {
		t.Fatalf("later reads moved %q seq %d to %q seq %d", stalled.Reason, stalled.StatusSeq, r.Reason, r.StatusSeq)
	}
	// An hour with no definite answer from the queue is too long to go on
	// saying it is not queued.
	gone := later
	gone.QueueCheckedAt = time.Now().Add(-61 * time.Minute)
	waits.set(nil, gone)
	if r := row(); r.NeedsAttention(false) {
		t.Fatalf("the queue unread for an hour: %s %q, want its wait again", r.Activity, r.Reason)
	}
	waits.set(nil, pending(time.Hour))
	if r := row(); !r.NeedsAttention(false) {
		t.Fatalf("the queue read again: %s %q, want the stall", r.Activity, r.Reason)
	}
	// Someone queues it: the session waits on its condition again.
	waits.set(nil, pending(0))
	if r := row(); r.Activity != domain.ActivityWaitingCI || r.NeedsAttention(false) || e.sched.Stalled(run.ID, r.Activity) != "" {
		t.Fatalf("queued: %s %q stalled %q, want waiting for CI again", r.Activity, r.Reason, e.sched.Stalled(run.ID, r.Activity))
	}
}

// A session that waits on a process of its own is not flagged: the process
// may be what queues the pull request, and the wait is what keeps a saved
// session awake for it.
func TestAReadyPullRequestDoesNotStallAWaitOnAProcess(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.WaitConditions = waits
		cfg.StallThreshold = time.Hour
	})
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	ready := checking(time.Now())
	ready.Spec, ready.QueueCheckedAt, ready.ReadySince = "pr:acme/app#7:merged", ready.SourceCheckedAt, time.Now().Add(-time.Hour)
	// Beside a second condition nobody can read, the first is still one
	// that can wake the agent, as it is without this rule.
	unread := checking(time.Now().Add(-2 * time.Hour))
	unread.Spec = "pr:acme/app#8:merged"
	waits.set(nil, ready, unread)
	if err := e.sched.ReportWaiting(ctx, run.ID, "wait-merge", protocol.CoordWaitingForProcess, "a script that queues #7", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	e.sched.refreshActivities(ctx)
	r, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.Activity != domain.ActivityWaitingTools || r.NeedsAttention(false) {
		t.Fatalf("ready for an hour beside the session's own process: %s %q, want waiting for it still", r.Activity, r.Reason)
	}
}

// Unread mail comes before a pull request nobody queued: the agent, once it
// has a turn, can queue it itself.
func TestUnreadMailShowsBeforeAPullRequestNobodyQueued(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e := newOwedEnv(t, func(cfg *Config) { cfg.WaitConditions = waits })
	ready := checking(time.Now())
	ready.Spec, ready.QueueCheckedAt, ready.ReadySince = "pr:acme/app#7:merged", ready.SourceCheckedAt, time.Now().Add(-time.Hour)
	waits.set(nil, ready)
	if err := e.sched.ReportWaiting(t.Context(), e.run.ID, "wait-merge", protocol.CoordWaitingForCI, "the merge of #7", time.Now()); err != nil {
		t.Fatal(err)
	}
	e.park(t)
	e.parkedFor(time.Hour, 2*time.Hour)
	if row := e.row(t); e.sched.Stalled(e.run.ID, row.Activity) != domain.StallReadyNotQueued {
		t.Fatalf("ready and not queued: %s %q stalled %q", row.Activity, row.Reason, e.sched.Stalled(e.run.ID, row.Activity))
	}
	e.mail(t, e.peer.ID, "", "a question", 11*time.Minute)
	if row := e.row(t); e.sched.Stalled(e.run.ID, row.Activity) != domain.StallOwedWake || !strings.Contains(row.Reason, "started no turn") {
		t.Fatalf("with unread mail: %s %q stalled %q, want the owed wake", row.Activity, row.Reason, e.sched.Stalled(e.run.ID, row.Activity))
	}
	if _, _, _, err := e.db.DeliverRunMessages(t.Context(), e.run.ID, "", 10); err != nil {
		t.Fatal(err)
	}
	if row := e.row(t); e.sched.Stalled(e.run.ID, row.Activity) != domain.StallReadyNotQueued {
		t.Fatalf("the mail read: %s %q stalled %q, want ready and not queued again", row.Activity, row.Reason, e.sched.Stalled(e.run.ID, row.Activity))
	}
}

// What every member of the workspace reads of a wait holds no condition's
// spec: some of them may not see the repository or session it names.
func TestAWaitsSharedTextNamesNoTarget(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 23, 2, 0, 0, 0, time.UTC)
	for spec, name := range map[string]string{
		"pr:acme/private#7:merged": "a pull request's merge", "pr:acme/private#7:checks": "a pull request's checks",
		"checks:acme/private@release": "a commit's checks", "run:run-private:finished": "another session's end",
		"run:run-private:reported": "another session's report", "terminal:private:exited": "a terminal command's exit", "time:20m": "a set time",
	} {
		parsed, err := protocol.ParseWaitSpec(spec)
		if err != nil {
			t.Fatal(err)
		}
		pending := WaitCondition{Spec: spec, Kind: parsed.Kind, State: waitPending, CreatedAt: now, LastCheckedAt: now, SourceCheckedAt: now, NextCheckAt: now.Add(time.Minute)}
		untold, unread, never := pending, pending, pending
		untold.State, untold.ResolvedAt = waitResolved, now.Add(-time.Hour)
		unread.SourceCheckedAt = now.Add(-2 * time.Hour)
		never.SourceCheckedAt = time.Time{}
		for _, c := range []WaitCondition{pending, untold, unread, never} {
			wait, stranded, _ := classifyWait([]WaitCondition{c}, time.Time{}, now)
			if strings.Contains(wait.Detail+stranded, spec) || !strings.Contains(wait.Detail, name) {
				t.Errorf("%s: detail %q, reason %q; want %q and no spec", spec, wait.Detail, stranded, name)
			}
		}
		mail := &store.OwedMail{From: "run-self", Key: "wait:1", Body: domain.WaitNoticeLead + spec + " resolved: failed.", CreatedAt: now.Add(-time.Hour)}
		if got := owedText("run-self", mail, now.Add(-time.Hour), now); !strings.HasPrefix(got, name+" resolved; the agent was told at ") {
			t.Errorf("%s: owed wake reads %q, want %q and no spec", spec, got, name)
		}
	}
}
