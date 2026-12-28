package scheduler

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestAReportWithTheShownSummaryReplacesTheShownWait: on a harness that
// reports no turn end, a waiting report that repeats the summary of the wait
// a parked run shows replaces that wait.
func TestAReportWithTheShownSummaryReplacesTheShownWait(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchOn(t, "fake")
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if err := e.sched.ReportWaiting(ctx, run.ID, "report-1", protocol.CoordWaitingForCI, "the build", time.Now()); err != nil {
		t.Fatal(err)
	}
	quietFor(t, e)
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Activity != domain.ActivityWaitingCI || row.Reason != "the build" {
		t.Fatalf("the turn ended: got %s %q, want waiting-ci %q", row.Activity, row.Reason, "the build")
	}

	if err = e.sched.ReportWaiting(ctx, run.ID, "report-2", "", "the build", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.WaitChanged(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if row, err = e.db.GetRun(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if row.Activity != domain.ActivityWaitingAgents || row.Reason != "the build" || e.sched.Wait(run.ID, row.Activity) == nil {
		t.Fatalf("the second report: got %s %q wait %+v, want waiting-agents %q with its wait",
			row.Activity, row.Reason, e.sched.Wait(run.ID, row.Activity), "the build")
	}
}

// TestASummaryIsTheReasonOnlyInItsOwnState: a waiting or answered summary
// shows as the run's reason only while the run shows that wait or answer.
// When a request for a member outranks it, the reason is the server's, so a
// summary that reads like one of the server's reasons decides nothing.
func TestASummaryIsTheReasonOnlyInItsOwnState(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		summary  string
		answered bool
	}{
		{summary: needsInputReasonPrefix + "which region should the bucket use?"},
		{summary: blockedReasonPrefix + "the deploy key"},
		{summary: usageLimitReason + "the team account", answered: true},
		{summary: "You've hit your limit · resets 5pm"},
		{summary: domain.BehindTurnReasonPrefix + "the merge queue" + domain.InterruptOrWait, answered: true},
		{summary: acpStoppedReason + "max_tokens"},
	} {
		t.Run(tc.summary, func(t *testing.T) {
			t.Parallel()
			e := newReportingEnv(t, nil)
			ctx := t.Context()
			run, _ := e.launchReporting(t)
			e.waitStoreStatus(t, run.ID, domain.RunRunning)
			report := func(r agentstatus.Report) {
				t.Helper()
				if err := e.sched.ReportAgentState(ctx, run.ID, r); err != nil {
					t.Fatalf("report %+v: %v", r, err)
				}
			}
			stored := func() *domain.Run {
				t.Helper()
				row, err := e.db.GetRun(ctx, run.ID)
				if err != nil {
					t.Fatal(err)
				}
				return row
			}
			shown := domain.ActivityWaitingAgents
			if tc.answered {
				shown = domain.ActivityAnswered
				if err := e.sched.ReportAnswered(ctx, run.ID, "report-1", tc.summary, time.Now()); err != nil {
					t.Fatal(err)
				}
			} else if err := e.sched.ReportWaiting(ctx, run.ID, "report-1", "", tc.summary, time.Now()); err != nil {
				t.Fatal(err)
			}
			report(agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle})
			if row := stored(); row.Activity != shown || row.Reason != tc.summary {
				t.Fatalf("reported: got %s %q, want %s with the summary", row.Activity, row.Reason, shown)
			}

			report(permissionInput("open"))
			row := stored()
			if row.Activity != domain.ActivityNeedsYou || row.Reason != turnEndedReason {
				t.Fatalf("a permission request: got %s %q, want needs-you %q", row.Activity, row.Reason, turnEndedReason)
			}
			sc, err := e.sched.readSidecar(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if entry := e.sched.entryFromSidecar(row, sc); !entry.idleShown {
				t.Fatal("a restart would forget the wait the request outranks")
			}

			report(permissionInput("close"))
			if row := stored(); row.Activity != shown || row.Reason != tc.summary {
				t.Fatalf("the request answered: got %s %q, want %s with the summary again", row.Activity, row.Reason, shown)
			}
		})
	}
}
