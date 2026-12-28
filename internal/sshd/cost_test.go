package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/cost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// costEnv builds a test env whose cost seam is the real service, wired
// the way the server wires it: it consumes the env's bus and guards the
// run controller's admission path.
func costEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnv(t, func(c *Config) { guardWithCosts(t, c) })
}

func guardWithCosts(t *testing.T, c *Config) {
	t.Helper()
	svc, err := cost.New(cost.Config{Store: c.Store, Bus: c.Bus})
	if err != nil {
		t.Fatalf("cost.New: %v", err)
	}
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("cost.Start: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	c.Services.Costs = svc
	c.Runs = GuardRuns(c.Runs, svc, c.Store)
}

// The handoff's co-author phase reaches the scheduler's idempotent
// recorder through the budget wrapper the server always installs.
func TestHandoffThroughTheBudgetGateRecordsTheOperation(t *testing.T) {
	t.Parallel()
	e := costEnv(t)
	_, grace := addMember(t, e, "Grace", domain.RoleCollaborator, false)

	if err := controlClient(t, e).Call(protocol.MethodRunHandoff, protocol.RunHandoffParams{
		RunID: string(e.run.ID), ToMemberID: string(grace.ID),
	}, nil); err != nil {
		t.Fatalf("run.handoff: %v", err)
	}
	want := fmt.Sprintf("handoff-operation:%s:%s", e.run.ID, e.member.ID)
	if calls := e.runs.Calls(); len(calls) != 1 || calls[0] != want {
		t.Fatalf("handoff asked the scheduler for %v, want only %q", calls, want)
	}
}

// A workspace hits its cap: the new run is refused with a clear error, the
// run already running finishes untouched and keeps its metered record,
// and an admin's override admits the next run.
func TestWorkspaceBudgetRefusesNewRunsUntilAdminOverrides(t *testing.T) {
	t.Parallel()
	e := costEnv(t)
	ctx := context.Background()
	control := controlAs(t, e, e.signer)

	budgetEvents, err := e.bus.Subscribe(ctx, events.SubscribeOptions{
		Filter: events.Filter{Types: []events.Type{events.TypeBudget}},
	})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer func() { _ = budgetEvents.Close() }()

	var budget protocol.BudgetResult
	if err := control.Call(protocol.MethodBudgetSet, protocol.BudgetSetParams{
		WorkspaceID: string(e.ws.ID), LimitUSD: 1, WarnUSD: 0.5,
	}, &budget); err != nil {
		t.Fatalf("budget.set: %v", err)
	}
	if budget.Budget == nil || budget.Budget.LimitUSD != 1 || budget.State != string(events.BudgetOK) {
		t.Fatalf("budget after set = %+v, want a $1 cap in state ok", budget)
	}

	// The adapter meters Ada's running run past the cap.
	if _, err := e.bus.Publish(ctx, events.Event{
		WorkspaceID: e.ws.ID,
		RunID:       e.run.ID,
		Payload: events.RunCostPayload{
			InputTokens: 40124, OutputTokens: 1834, CostUSD: 1.25, Metered: true,
		},
	}); err != nil {
		t.Fatalf("publish run cost: %v", err)
	}
	eventually(t, "the workspace's spend to reach the cap", func() bool {
		budget = protocol.BudgetResult{}
		if err := control.Call(protocol.MethodBudgetGet, protocol.BudgetGetParams{
			WorkspaceID: string(e.ws.ID),
		}, &budget); err != nil {
			t.Fatalf("budget.get: %v", err)
		}
		return budget.State == string(events.BudgetExceeded)
	})
	if budget.Spend.CostUSD != 1.25 || budget.Spend.Metered != 1 || budget.Advisory {
		t.Fatalf("spend = %+v, want $1.25 fully metered", budget.Spend)
	}

	// The crossing is announced on the bus for the timeline and notifications.
	wantBudgetEvent(t, budgetEvents, events.BudgetExceeded)

	// A new run is refused, and the refusal happens before the scheduler
	// is ever asked.
	launchErr := control.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(e.ws.ID), Task: "another thing", Harness: "claude", Mode: "tui",
	}, nil)
	if launchErr == nil {
		t.Fatal("run.launch succeeded past the cap")
	}
	if !strings.Contains(launchErr.Error(), "workspace budget exceeded") ||
		!strings.Contains(launchErr.Error(), "$1.25 of its $1.00 cap") {
		t.Fatalf("refusal = %v, want a clear budget message", launchErr)
	}
	for _, call := range e.runs.Calls() {
		if strings.HasPrefix(call, "launch:") {
			t.Fatalf("scheduler was asked to launch past the cap: %q", call)
		}
	}

	// Reopening a retained run is also admitted against the cap; it must not
	// bypass budget control just because it addresses an existing row.
	ended := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "done", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.db.CreateRun(ctx, ended); err != nil {
		t.Fatalf("create the ended session: %v", err)
	}
	if _, err := e.store.UpdateRunStatus(ctx, ended.ID, domain.RunMerged, "closed", "", nil, nil); err != nil {
		t.Fatalf("end the session: %v", err)
	}
	relaunchErr := control.Call(protocol.MethodRunRelaunch, protocol.RunIDParams{
		RunID: string(ended.ID),
	}, nil)
	if relaunchErr == nil || !strings.Contains(relaunchErr.Error(), "workspace budget exceeded") {
		t.Fatalf("run.relaunch succeeded past the cap: %v", relaunchErr)
	}
	for _, call := range e.runs.Calls() {
		if strings.HasPrefix(call, "relaunch:") {
			t.Fatalf("scheduler was asked to reopen past the cap: %q", call)
		}
	}

	// The run already running is never touched: it finishes on its own and
	// its metered record survives the terminal transition.
	if _, err := e.bus.Publish(ctx, events.Event{
		WorkspaceID: e.ws.ID,
		RunID:       e.run.ID,
		Payload:     events.RunStatusPayload{From: domain.RunRunning, To: domain.RunMerged},
	}); err != nil {
		t.Fatalf("publish terminal status: %v", err)
	}
	for _, call := range e.runs.Calls() {
		if strings.HasPrefix(call, "kill:") || strings.HasPrefix(call, "close:") {
			t.Fatalf("budget enforcement stopped a running session: %q", call)
		}
	}
	var report protocol.CostReportResult
	eventually(t, "the finished session's usage to settle", func() bool {
		report = protocol.CostReportResult{}
		if err := control.Call(protocol.MethodCostReport, protocol.CostReportParams{
			WorkspaceID: string(e.ws.ID),
		}, &report); err != nil {
			t.Fatalf("cost.report: %v", err)
		}
		return len(report.Runs) == 1
	})
	if !report.Runs[0].Metered || report.Runs[0].CostUSD != 1.25 || report.Total.Unmetered != 0 {
		t.Fatalf("report = %+v, want the session still metered at $1.25", report)
	}
	if report.Runs[0].MemberID != string(e.member.ID) || len(report.Members) != 1 {
		t.Fatalf("attribution = %+v, want the session's usage on its owner", report.Members)
	}

	// Only an admin may move the budget.
	viewerSigner, _ := addMember(t, e, "Vera", domain.RoleViewer, false)
	wantDenied(t, controlAs(t, e, viewerSigner).Call(protocol.MethodBudgetSet, protocol.BudgetSetParams{
		WorkspaceID: string(e.ws.ID), LimitUSD: 100,
	}, nil), "viewer budget.set")

	// The admin overrides the cap; the next run is admitted.
	if err := control.Call(protocol.MethodBudgetSet, protocol.BudgetSetParams{
		WorkspaceID: string(e.ws.ID), LimitUSD: 1, Override: true,
	}, &budget); err != nil {
		t.Fatalf("budget.set override: %v", err)
	}
	if budget.State != string(events.BudgetExceeded) || budget.Budget == nil || !budget.Budget.Override {
		t.Fatalf("budget after override = %+v, want still exceeded but overridden", budget)
	}
	var launched protocol.RunResult
	if err := control.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(e.ws.ID), Task: "another thing", Harness: "claude", Mode: "tui",
	}, &launched); err != nil {
		t.Fatalf("run.launch under override: %v", err)
	}
	if launched.Run.ID == "" {
		t.Fatal("override admitted the session but returned nothing")
	}
}

// A run whose harness has no adapter is recorded as unmetered when it
// finishes - not as free - and every surface that reports it says so.
func TestRunWithoutAdapterIsUnmeteredNotZero(t *testing.T) {
	t.Parallel()
	e := costEnv(t)
	ctx := context.Background()
	control := controlAs(t, e, e.signer)

	costs, err := e.bus.Subscribe(ctx, events.SubscribeOptions{
		Filter: events.Filter{Types: []events.Type{events.TypeRunCost}},
	})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer func() { _ = costs.Close() }()

	if _, err := e.bus.Publish(ctx, events.Event{
		WorkspaceID: e.ws.ID,
		RunID:       e.run.ID,
		Payload:     events.RunStatusPayload{From: domain.RunRunning, To: domain.RunFailed},
	}); err != nil {
		t.Fatalf("publish terminal status: %v", err)
	}

	var report protocol.CostReportResult
	eventually(t, "the unmetered run to be recorded", func() bool {
		report = protocol.CostReportResult{}
		if err := control.Call(protocol.MethodCostReport, protocol.CostReportParams{
			WorkspaceID: string(e.ws.ID),
		}, &report); err != nil {
			t.Fatalf("cost.report: %v", err)
		}
		return len(report.Runs) == 1
	})
	if report.Runs[0].Metered || report.Total.Unmetered != 1 || report.Total.CostUSD != 0 {
		t.Fatalf("report = %+v, want one unmetered run and no invented numbers", report)
	}

	// The unmetered signal reaches the bus, so consumers can tell "not
	// measured" from "cost nothing".
	signal := waitForPayload(t, costs, "an unmetered run.cost signal", func(p events.Payload) bool {
		_, ok := p.(events.RunCostPayload)
		return ok
	}).(events.RunCostPayload)
	if signal.Metered {
		t.Fatalf("run.cost signal = %+v, want it marked unmetered", signal)
	}

	// A budget over that spend is advisory and says so.
	var budget protocol.BudgetResult
	if err := control.Call(protocol.MethodBudgetSet, protocol.BudgetSetParams{
		WorkspaceID: string(e.ws.ID), LimitUSD: 5,
	}, &budget); err != nil {
		t.Fatalf("budget.set: %v", err)
	}
	if !budget.Advisory || budget.State != string(events.BudgetOK) {
		t.Fatalf("budget = %+v, want an advisory budget in state ok", budget)
	}
}

func wantBudgetEvent(t *testing.T, sub events.Subscription, want events.BudgetState) {
	t.Helper()
	waitForPayload(t, sub, fmt.Sprintf("a %q budget event", want), func(p events.Payload) bool {
		b, ok := p.(events.BudgetPayload)
		return ok && b.State == want
	})
}

// waitForPayload consumes a subscription until match accepts a payload,
// failing on a deadline rather than blocking the test run.
func waitForPayload(t *testing.T, sub events.Subscription, what string, match func(events.Payload) bool) events.Payload {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case e, ok := <-sub.Events():
			if !ok {
				t.Fatalf("subscription closed before %s", what)
			}
			if match(e.Payload) {
				return e.Payload
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// The server always wraps its run controller in the budget gate; a
// session's refused publish must still reach its page through run.get.
func TestRunGetShowsPublishRefusalsThroughTheBudgetGate(t *testing.T) {
	t.Parallel()
	e := costEnv(t)
	want := protocol.PublishRefusal{Branch: "cloudfield/feature", Outcome: "too_large", Head: "0123456789abcdef0123456789abcdef01234567", Note: "over the bound"}
	e.runs.mu.Lock()
	e.runs.refusals = map[domain.RunID][]protocol.PublishRefusal{e.run.ID: {want}}
	e.runs.mu.Unlock()
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(e.run.ID)})
	if perr != nil {
		t.Fatal(perr)
	}
	var got protocol.RunResult
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Run.PublishRefusals) != 1 || got.Run.PublishRefusals[0] != want {
		t.Fatalf("run.get publish_refusals = %+v, want [%+v]", got.Run.PublishRefusals, want)
	}
}
