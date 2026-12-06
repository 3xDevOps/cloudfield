package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/coord"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/memberevent"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
	"github.com/3xDevOps/cloudfield/internal/watch"
)

// recordedEvents keeps the member events a recorder writes.
type recordedEvents struct {
	memberevent.Store
	mu  sync.Mutex
	got []*store.MemberEvent
}

func (r *recordedEvents) RecordMemberEvent(ctx context.Context, e *store.MemberEvent) (bool, error) {
	r.mu.Lock()
	r.got = append(r.got, e)
	r.mu.Unlock()
	return r.Store.RecordMemberEvent(ctx, e)
}

// reportingSocket is a test scheduler behind a real coordination service, so
// a run.report takes the path a reporter's does.
func reportingSocket(t *testing.T) (*testEnv, func(...domain.LaunchMode) (*domain.Run, *protocol.Client)) {
	t.Helper()
	e := newTestEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")))
	// Unix socket paths must stay short.
	dir, err := os.MkdirTemp("", "rr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	svc, err := coord.New(coord.Config{Dir: filepath.Join(dir, "coord"), Store: e.db, Mail: e.db, Bus: e.bus, Peers: noOverlaps{}, Reports: e.sched})
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	e.sched.UseCoordination(svc, filepath.Join(dir, "bin"))
	return e, func(mode ...domain.LaunchMode) (*domain.Run, *protocol.Client) {
		t.Helper()
		launchMode := domain.LaunchTUI
		if len(mode) > 0 {
			launchMode = mode[0]
		}
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "add OAuth login", "claude", launchMode)
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		e.waitStoreStatus(t, run.ID, domain.RunRunning)
		conn, err := net.Dial("unix", filepath.Join(dir, "coord", string(run.ID), coordtransport.SocketName))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		client := protocol.NewClient(conn)
		if err := client.Call(protocol.MethodRunReport, protocol.RunReportParams{State: string(agentstatus.Working), TurnStart: true}, nil); err != nil {
			t.Fatalf("run.report working: %v", err)
		}
		return run, client
	}
}

// A run.report's reason is only shown: one that reads like a reason the
// server writes leaves the run waiting, as any other text does.
func TestAReportedReasonDecidesNoState(t *testing.T) {
	t.Parallel()
	e, launch := reportingSocket(t)
	for _, reason := range []string{
		"agent reported failure",
		"agent reported success",
		"stalled: possibly — no output for 12m",
		"needs input: which database?",
		domain.UsageLimitReasonPrefix + "claude",
		domain.BlockedReasonPrefix + "the build",
		domain.WaitBrokenReasonPrefix + "nothing to wait on",
		domain.InterruptedReason,
		"enhanced session failed: gone",
	} {
		run, client := launch()
		if err := client.Call(protocol.MethodRunReport, protocol.RunReportParams{State: string(agentstatus.Idle), Reason: reason}, nil); err != nil {
			t.Fatalf("run.report %q: %v", reason, err)
		}
		got := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
		e.sched.mu.Lock()
		cause := e.sched.runs[run.ID].cause
		e.sched.mu.Unlock()
		if got.Activity != domain.ActivityWaiting || cause == events.CauseStall || cause == events.CauseReport {
			t.Errorf("reason %q: activity %s, cause %s, reason %q; want waiting with no stall or report cause", reason, got.Activity, cause, got.Reason)
		}
	}
}

// A Background run that needs its member for what it reported as values,
// here a usage limit whose reason is not the vendor's message, keeps its
// member's inbox event in a workspace with questions on, whatever its reason
// reads like. With no open input, the watch records a needs-you run as this
// report event (watch.eventOf).
func TestAReportedReasonKeepsTheMembersEvent(t *testing.T) {
	t.Parallel()
	e, launch := reportingSocket(t)
	ctx := t.Context()
	if err := e.db.SetWorkspaceQuestions(ctx, e.ws.ID, true, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.SetGrant(ctx, store.GrantChange{Member: e.member.ID, Workspace: e.ws.ID,
		Capabilities: []store.GrantCapability{store.CapAnswerQuestions}, Writer: store.GrantWriter{By: e.member.ID, Via: "cli"}}); err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{"needs input: which database?", domain.UsageLimitReasonPrefix + "claude"} {
		run, client := launch(domain.LaunchHeadless)
		if err := client.Call(protocol.MethodRunReport, protocol.RunReportParams{State: string(agentstatus.Idle), Reason: reason, UsageLimit: true}, nil); err != nil {
			t.Fatalf("run.report %q: %v", reason, err)
		}
		got := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
		if got.Activity != domain.ActivityNeedsYou {
			t.Fatalf("reason %q: activity %s, want needs-you for the usage limit", reason, got.Activity)
		}
		if inputs, _ := e.sched.InputState(run.ID); len(inputs) != 0 {
			t.Fatalf("reason %q: open inputs %+v, want none", reason, inputs)
		}
		recorded := &recordedEvents{Store: e.db}
		rec := memberevent.New(recorded)
		if err := rec.Record(ctx, memberevent.Event{Member: e.member.ID, Run: got, Kind: memberevent.KindReport,
			NeedKey: domain.ReportNeed(got.ID, got.StatusSeq)}); err != nil {
			t.Fatal(err)
		}
		if len(recorded.got) != 1 {
			t.Errorf("reason %q: recorded %d member events, want the run's one", reason, len(recorded.got))
			continue
		}
		ev := recorded.got[0]
		if ev.State != store.MemberEventInbox {
			t.Errorf("reason %q: event %s routed %q, want it in the member's inbox", reason, ev.State, ev.Payload.Route)
		}
	}
}

// grantReads counts reads of a member's grant.
type grantReads struct {
	memberevent.Store
	mu    sync.Mutex
	reads int
}

func (g *grantReads) DelegateAuthority(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (*store.Authority, error) {
	g.mu.Lock()
	g.reads++
	g.mu.Unlock()
	return g.Store.DelegateAuthority(ctx, member, ws)
}

func (g *grantReads) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.reads
}

// delegateProbe notes, for each event recorded, whether the recorder read
// the grant for it, which it does only for a need a delegate's capability
// may cover.
type delegateProbe struct {
	*memberevent.Recorder
	grants   *grantReads
	mu       sync.Mutex
	delegate map[domain.RunID]bool
}

func (p *delegateProbe) Record(ctx context.Context, e memberevent.Event) error {
	before := p.grants.count()
	err := p.Recorder.Record(ctx, e)
	p.mu.Lock()
	p.delegate[e.Run.ID] = p.grants.count() > before
	p.mu.Unlock()
	return err
}

// A Background run the scheduler recorded at a usage limit gives its member
// an event no delegate may take, whatever the vendor's message reads like;
// a run whose reason reads like a usage limit with none recorded gives an
// ordinary one. Both go through the watch a grant holds on the run.
func TestARecordedUsageLimitIsForAPerson(t *testing.T) {
	t.Parallel()
	e, launch := reportingSocket(t)
	ctx := t.Context()
	if _, err := e.db.SetGrant(ctx, store.GrantChange{Member: e.member.ID, Workspace: e.ws.ID,
		Capabilities: []store.GrantCapability{store.CapAnswerQuestions}, Writer: store.GrantWriter{By: e.member.ID, Via: "cli"}}); err != nil {
		t.Fatal(err)
	}
	grants := &grantReads{Store: e.db}
	probe := &delegateProbe{Recorder: memberevent.New(grants), grants: grants, delegate: map[domain.RunID]bool{}}
	svc, err := watch.New(watch.Config{Store: storetest.Unscoped{DB: e.db}, Bus: e.bus, Runs: e.sched, Events: probe})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	const vendor = "You've hit your limit · resets 5pm"
	for _, tc := range []struct {
		name     string
		mode     domain.LaunchMode
		report   func(*domain.Run, *protocol.Client) error
		delegate bool
	}{
		{"recorded usage limit", domain.LaunchHeadless, func(_ *domain.Run, c *protocol.Client) error {
			return c.Call(protocol.MethodRunReport, protocol.RunReportParams{State: string(agentstatus.Idle), Reason: vendor, UsageLimit: true}, nil)
		}, false},
		{"look-alike", domain.LaunchTUI, func(r *domain.Run, c *protocol.Client) error {
			if err := e.sched.ReportBlocked(ctx, r.ID, "report-1", vendor, time.Now().UTC()); err != nil {
				return err
			}
			return c.Call(protocol.MethodRunReport, protocol.RunReportParams{State: string(agentstatus.Idle), TurnEnd: string(agentstatus.TurnDone)}, nil)
		}, true},
	} {
		run, client := launch(tc.mode)
		if err := tc.report(run, client); err != nil {
			t.Fatalf("%s: report: %v", tc.name, err)
		}
		if got := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention); got.Activity != domain.ActivityNeedsYou {
			t.Fatalf("%s: activity %s, reason %q; want needs-you", tc.name, got.Activity, got.Reason)
		}
		if _, err := svc.Follow(ctx, e.member.ID, run.ID); err != nil {
			t.Fatalf("%s: Follow: %v", tc.name, err)
		}
		probe.mu.Lock()
		delegate, recorded := probe.delegate[run.ID]
		probe.mu.Unlock()
		if !recorded || delegate != tc.delegate {
			t.Errorf("%s: recorded %t, a delegate's grant read for it %t; want recorded, %t", tc.name, recorded, delegate, tc.delegate)
		}
	}
}

// A run the server stops on Ada's usage limit, Standard or Enhanced, with no
// account to move to or fallback off, gives its member an event no delegate
// may take; a run whose reason only starts like that stop, with no usage
// limit recorded, gives an ordinary one.
func TestAServerUsageStopIsForAPerson(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		mode   domain.LaunchMode
		opts   domain.LaunchOptions
		reason string
	}{
		{"enhanced, no account", domain.LaunchACP, domain.LaunchOptions{}, "Usage limit reached on Ada's account; no other account is shared to fall back on"},
		{"enhanced, fallback off", domain.LaunchACP, domain.LaunchOptions{Fallback: domain.AccountFallback{Disabled: true}}, "Usage limit reached on Ada's account; fallback is off for this session"},
		{"standard, no account", domain.LaunchTUI, domain.LaunchOptions{}, "Usage limit reached on Ada's account; no other account is shared to fall back on"},
		{"standard, fallback off", domain.LaunchTUI, domain.LaunchOptions{Fallback: domain.AccountFallback{Disabled: true}}, "Usage limit reached on Ada's account; fallback is off for this session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, _, _ := newFallbackEnv(t, enhancedClaude)
			ctx := t.Context()
			if _, err := e.db.SetGrant(ctx, store.GrantChange{Member: e.member.ID, Workspace: e.ws.ID,
				Capabilities: []store.GrantCapability{store.CapActMessage}, Writer: store.GrantWriter{By: e.member.ID, Via: "cli"}}); err != nil {
				t.Fatal(err)
			}
			task := "fix it"
			if tc.mode == domain.LaunchACP {
				task = ""
			}
			run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, task, "claude", tc.mode, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if tc.mode == domain.LaunchACP {
				waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
				_, _ = e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptUsageLimit}, false, nil)
			} else {
				e.waitStoreStatus(t, run.ID, domain.RunRunning)
				if err = e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"}); err != nil {
					t.Fatal(err)
				}
				limit, ok := agentstatus.FromClaudeHook([]byte(`{"session_id":"sess-1","hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"You've hit your session limit · resets 3pm (UTC)"}`))
				if !ok {
					t.Fatal("the StopFailure hook was not mapped")
				}
				if err = e.sched.ReportAgentState(ctx, run.ID, limit); err != nil {
					t.Fatal(err)
				}
			}
			got := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
			if got.Reason != tc.reason {
				t.Fatalf("reason %q, want %q", got.Reason, tc.reason)
			}
			grants := &grantReads{Store: e.db}
			rec := memberevent.New(grants)
			record := func(r *domain.Run) bool {
				t.Helper()
				before := grants.count()
				if rerr := rec.Record(ctx, memberevent.Event{Member: e.member.ID, Run: r, Kind: memberevent.KindReport,
					NeedKey: domain.ReportNeed(r.ID, r.StatusSeq), UsageLimit: e.sched.UsageLimited(r.ID)}); rerr != nil {
					t.Fatal(rerr)
				}
				return grants.count() > before
			}
			if record(got) {
				t.Error("the server's usage stop: a delegate's grant was read for it; want an event only a person acts on")
			}

			other, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchTUI, domain.LaunchOptions{})
			if err != nil {
				t.Fatal(err)
			}
			e.waitStoreStatus(t, other.ID, domain.RunRunning)
			if err = e.sched.ReportAgentState(ctx, other.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonFailed}); err != nil {
				t.Fatal(err)
			}
			lookAlike := e.waitStoreStatus(t, other.ID, domain.RunNeedsAttention)
			lookAlike.Reason = agentstatus.ReasonReporterPrefix + tc.reason
			if !record(lookAlike) {
				t.Error("an agent's text that reads like the server's usage stop: no delegate's grant was read for it; want an ordinary event")
			}
		})
	}
}

// The reported values decide the state, whatever the reason beside them
// says; a staged reporter's exact wording still says what they say.
func TestReportedValuesDecideTheState(t *testing.T) {
	t.Parallel()
	e, launch := reportingSocket(t)
	for _, tc := range []struct {
		name     string
		report   protocol.RunReportParams
		activity domain.RunActivity
		reason   string
	}{
		{"failed", protocol.RunReportParams{TurnEnd: "failed", Reason: "needs input: which database?"}, domain.ActivityFailed, agentstatus.ReasonFailed},
		{"done", protocol.RunReportParams{TurnEnd: "done", Reason: "agent reported failure"}, domain.ActivityWaiting, turnEndedReason},
		{"cancelled", protocol.RunReportParams{TurnEnd: "cancelled"}, domain.ActivityWaiting, agentstatus.ReasonCancelled},
		{"staged failed", protocol.RunReportParams{Reason: "agent failed"}, domain.ActivityFailed, agentstatus.ReasonFailed},
		{"staged done", protocol.RunReportParams{Reason: "agent idle"}, domain.ActivityWaiting, turnEndedReason},
		{"text", protocol.RunReportParams{Reason: "compiling"}, domain.ActivityWaiting, "agent: compiling"},
	} {
		run, client := launch()
		tc.report.State = string(agentstatus.Idle)
		if err := client.Call(protocol.MethodRunReport, tc.report, nil); err != nil {
			t.Fatalf("%s: run.report: %v", tc.name, err)
		}
		got := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
		if got.Activity != tc.activity || got.Reason != tc.reason {
			t.Errorf("%s: activity %s, reason %q; want %s, %q", tc.name, got.Activity, got.Reason, tc.activity, tc.reason)
		}
	}
	run, client := launch()
	if err := client.Call(protocol.MethodRunReport, protocol.RunReportParams{State: string(agentstatus.Working), Tasks: 2, Reason: "needs input: x"}, nil); err != nil {
		t.Fatalf("run.report tasks: %v", err)
	}
	waitFor(t, "the background reason", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.Reason == "working in background: 2 tasks" && r.Activity == domain.ActivityWaitingAgents
	})
	err := client.Call(protocol.MethodRunReport, protocol.RunReportParams{State: string(agentstatus.Idle), TurnEnd: "over"}, nil)
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidParams {
		t.Errorf("run.report turn_end over = %v, want invalid params", err)
	}
}

// A working report with tasks 0 is an ordinary one: the run works on its
// turn, and waits on no background task.
func TestNoTasksIsNoBackgroundWait(t *testing.T) {
	t.Parallel()
	e, launch := reportingSocket(t)
	run, client := launch()
	if err := client.Call(protocol.MethodRunReport, protocol.RunReportParams{State: string(agentstatus.Working), Tasks: 2}, nil); err != nil {
		t.Fatalf("run.report tasks 2: %v", err)
	}
	waitFor(t, "the background wait", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.Activity == domain.ActivityWaitingAgents
	})
	if err := client.Call(protocol.MethodRunReport, json.RawMessage(`{"state":"working","tasks":0}`), nil); err != nil {
		t.Fatalf("run.report tasks 0: %v", err)
	}
	waitFor(t, "the turn's work", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.Status == domain.RunRunning && r.Activity == domain.ActivityWorking &&
			!strings.HasPrefix(r.Reason, agentstatus.ReasonBackground)
	})
}
