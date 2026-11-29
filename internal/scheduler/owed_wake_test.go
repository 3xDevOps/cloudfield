package scheduler

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// unreadChildMail stands in for a parent whose subsessions all finished and
// whose reports sit unread in its inbox.
type unreadChildMail struct {
	store.Store
}

func (unreadChildMail) UnfinishedChildren(context.Context, domain.RunID, time.Time) (int, int, error) {
	return 0, 1, nil
}

// Today on main: a parked parent whose finished subsession's report is unread
// reads "waiting for agents" for as long as the mail stays unread, however
// long ago the wake was owed. Nothing asks a person.
func TestTodayUnreadSubsessionMailNeverNeedsYou(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.Store = unreadChildMail{Store: cfg.Store}
		cfg.StallThreshold = time.Hour
	})
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	quietFor(t, e)
	e.sched.refreshActivities(ctx)
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Activity != domain.ActivityWaitingAgents || row.Reason != "1 unread subsession message" || row.NeedsAttention(false) {
		t.Fatalf("got %s %q needs you %v, want waiting for agents on 1 unread subsession message", row.Activity, row.Reason, row.NeedsAttention(false))
	}
}

// Today on main: a condition that resolved and whose wake was written to the
// inbox backs no wait, so the session goes stale like one that named no
// condition and never needs a person, although no turn started after the wake.
func TestTodayAWrittenWakeThatStartsNoTurnNeverNeedsYou(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.WaitConditions = waits
		cfg.StallThreshold = time.Hour
	})
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if err := e.sched.ReportWaiting(ctx, run.ID, "wait-ci", protocol.CoordWaitingForCI, "CI on #582", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	passed := checking(time.Now())
	passed.State, passed.Summary = waitResolved, "checks 12 passed"
	passed.ResolvedAt, passed.DeliveredAt = time.Now(), time.Now()
	waits.set(nil, passed)
	if err := e.sched.WaitChanged(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	quietFor(t, e)
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Activity != domain.ActivityWaitingCI || !strings.Contains(row.Reason, waitedReasonPrefix) || row.NeedsAttention(false) {
		t.Fatalf("got %s %q needs you %v, want a stale CI wait that asks nobody", row.Activity, row.Reason, row.NeedsAttention(false))
	}
}
