package scheduler

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/coord"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A person's message queued behind an Enhanced turn before that turn
// reports success is new work once the next turn takes it.
func TestAMessageQueuedBeforeTheSuccessReopensIt(t *testing.T) {
	t.Parallel()
	r := newReturnEnv(t)
	ctx := t.Context()
	r.start(t)
	release := filepath.Join(r.dir, "release")
	if _, err := r.sched.Inject(ctx, r.lead, r.member.ID,
		domain.AgentPrompt{Text: "run while [ ! -e " + release + " ]; do sleep 0.05; done; echo released"}, false, nil); err != nil {
		t.Fatal(err)
	}
	r.waitAgentWorking(t, r.lead)
	if _, err := r.sched.Inject(ctx, r.lead, r.member.ID, domain.AgentPrompt{Text: "one more change"}, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.sched.FinishReported(ctx, r.lead, "lead-success", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the queued message's turn", func() bool { return countTurns(t, r.sched, r.lead) == 3 })
	waitFor(t, "the success set aside", func() bool { return r.idleReason(r.lead) == "" })
	if err := r.sched.ReportAnswered(ctx, r.lead, "answered-1", "changed", time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the answer in place of the success", func() bool {
		run := r.read(t, r.db)
		return run.Activity == domain.ActivityAnswered && run.Review == ""
	})
}

// A prompt that waits behind the turn that reports a Standard session's
// success reopens it with the next turn, whether typed in the terminal or
// sent from the dashboard. One the agent took during that turn does not,
// so a later turn of the agent's own leaves the success.
func TestAPromptQueuedInATerminalReopensASuccess(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name             string
		dashboard, taken bool
	}{
		{name: "typed"}, {name: "from the dashboard", dashboard: true}, {name: "typed and taken in the turn", taken: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newReportingEnv(t, nil)
			ctx := t.Context()
			run, _ := e.launchReporting(t)
			e.waitStoreStatus(t, run.ID, domain.RunRunning)
			report := func(r agentstatus.Report) *domain.Run {
				t.Helper()
				if err := e.sched.ReportAgentState(ctx, run.ID, r); err != nil {
					t.Fatal(err)
				}
				row, err := e.db.GetRun(ctx, run.ID)
				if err != nil {
					t.Fatal(err)
				}
				return row
			}
			prompted := agentstatus.Report{State: agentstatus.Working, TurnStart: true}
			e.pty.submit(run.ID)
			report(prompted)
			if tc.dashboard {
				if _, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "one more change"}, false, nil); err != nil {
					t.Fatal(err)
				}
			} else {
				e.pty.submit(run.ID)
			}
			if tc.taken {
				report(prompted)
			}
			if err := e.sched.FinishReported(ctx, run.ID, "done", domain.RunCompleted, time.Now()); err != nil {
				t.Fatal(err)
			}
			if row := report(waitingForInput); !row.AwaitsReview(false) {
				t.Fatalf("reported run = %+v, want Finished: review", row)
			}
			next := prompted
			if tc.taken {
				next = agentstatus.Report{State: agentstatus.Working}
			}
			if row := report(next); row.AwaitsReview(false) != tc.taken {
				t.Fatalf("run in the next turn = %s, review %q; want its success to stand: %v", row.Status, row.Review, tc.taken)
			}
		})
	}
}

// A Standard Codex session keeps its success through a turn the server's
// own notice started. A turn the server did not start is a person's, also
// one queued in the terminal before the success.
func TestACodexTurnTheServerDidNotStartReopensASuccess(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	ctx := t.Context()
	run, _ := e.launchOn(t, "codex")
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	srv.SetStatus("thread-1", "active")
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if err := e.sched.FinishReported(ctx, run.ID, "done", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	srv.SetStatus("thread-1", "idle")
	finished := func() bool {
		row, err := e.db.GetRun(ctx, run.ID)
		return err == nil && row.AwaitsReview(false)
	}
	waitFor(t, "Finished: review", finished)
	if err := e.sched.Wake(ctx, run.ID, "Cloudfield has 1 unacknowledged inbox item(s)."); err != nil {
		t.Fatal(err)
	}
	srv.SetStatus("thread-1", "active")
	waitFor(t, "the notice's turn", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID].agentReport.State == agentstatus.Working
	})
	if !finished() {
		t.Fatal("a turn the server's notice started set the success aside")
	}
	srv.SetStatus("thread-1", "idle")
	waitFor(t, "the notice's turn to end", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID].agentReport.State == agentstatus.Idle && !e.sched.runs[run.ID].serverTurn
	})
	srv.SetStatus("thread-1", "active")
	if row := e.waitStoreStatus(t, run.ID, domain.RunRunning); row.Review != "" {
		t.Fatalf("run in a person's turn = %+v, want no review", row)
	}
}

// An owner's decision that leaves work, made on a request of a session
// that reported success, wakes and reopens it. A relayed watch notice, and a
// decision that only tells it what happened, start no turn.
func TestAnOwnersDecisionReopensASuccess(t *testing.T) {
	t.Parallel()
	r := newReturnEnv(t)
	ctx := t.Context()
	r.start(t)
	if err := r.sched.FinishReported(ctx, r.lead, "lead-success", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the lead in Finished: review", func() bool { return r.read(t, r.db).AwaitsReview(false) })
	if _, err := r.svc.NotifyRun(ctx, r.lead, r.lead, "", "Cloudfield: watch wat-1 of Ada relays a notice", "wat-1", "relay:wn-1:"+string(r.lead)); err != nil {
		t.Fatal(err)
	}
	r.wantNoWake(t, 1, "a relayed notice")

	marks := &carrytest.Marks{}
	marks.Mark(r.lead, true)
	svc := carry.NewService(r.db, marks, &carrytest.Sink{})
	svc.SetSessions(r.sched.CarrySessions())
	decide := func(kind carry.RequestKind, allow bool) {
		t.Helper()
		id, err := svc.Raise(ctx, carry.Request{RunID: r.lead, WorkspaceID: r.ws.ID, Kind: kind, Ref: "refs/heads/fix", Old: "o1", New: "n1",
			Repository: "acme/app", Head: "n1", Login: "ada-gh", Rewritten: 1})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Decide(ctx, r.lead, id, allow, carry.Caller{Member: r.member.ID, Device: "laptop", Person: true}); err != nil {
			t.Fatal(err)
		}
	}
	decide(carry.RequestPublish, false)
	r.wantNoWake(t, 1, "a decision that leaves nothing to do")
	r.wantSuccess(t, 0)
	decide(carry.RequestForcePush, true)
	waitFor(t, "the decision to reopen the lead", func() bool { return r.read(t, r.db).Review == "" })
	r.wokenFor(t, 3)
}

// Mail that starts no turn reaches a Standard Codex session only as a
// steer: neither an idle thread nor a turn that ends first starts one.
func TestQuietMailStartsNoCodexTurn(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	ctx := domain.WithSteerOnly(t.Context())
	run, _ := e.launchOn(t, "codex")
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	srv.SetStatus("thread-1", "active")
	srv.SetStatus("thread-1", "idle")
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if err := e.sched.Wake(ctx, run.ID, "quiet while idle"); !errors.Is(err, domain.ErrPromptNotSent) {
		t.Fatalf("a wake for quiet mail with no turn = %v, want it not sent", err)
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "work"}, false, nil); err != nil {
		t.Fatal(err)
	}
	srv.FailSteers()
	if err := e.sched.Wake(ctx, run.ID, "quiet and late"); !errors.Is(err, domain.ErrPromptNotSent) {
		t.Fatalf("a wake for quiet mail whose turn ended = %v, want it not sent", err)
	}
	if got := promptTexts(t, srv.Requests("turn/start")); len(got) != 1 || got[0] != "work" {
		t.Fatalf("turns started for %q, want the person's message only", got)
	}
}

// A turn under a success its owner put off that needs an answer in the
// terminal shows it as Needs you, keeps the success and the owner's choice
// through it and any answered report, and shows them unchanged once
// answered.
func TestAnApprovalUnderASuccessKeepsTheReview(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	e.sched.mu.Lock()
	e.sched.runs[run.ID].appServer = true
	e.sched.mu.Unlock()
	report := func(r agentstatus.Report) *domain.Run {
		t.Helper()
		if err := e.sched.ReportAgentState(ctx, run.ID, r); err != nil {
			t.Fatal(err)
		}
		row, err := e.db.GetRun(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	if err := e.sched.FinishReported(ctx, run.ID, "done", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	report(waitingForInput)
	before, err := e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewLater, false)
	if err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	e.sched.runs[run.ID].serverTurn = true
	e.sched.mu.Unlock()
	working := agentstatus.Report{State: agentstatus.Working}
	report(working)
	asking := report(agentstatus.Report{State: agentstatus.Idle, Reason: appServerAskingReason})
	e.sched.mu.Lock()
	shown := e.sched.runs[run.ID].warned
	e.sched.mu.Unlock()
	if asking.Activity != domain.ActivityNeedsYou || shown != appServerAskingReason || asking.Review != domain.ReviewLater {
		t.Fatalf("run that waits for an answer = state %s, beside it %q, review %q; want Needs you with the wait, later", asking.Activity, shown, asking.Review)
	}
	if err = e.sched.ReportAnswered(ctx, run.ID, "answered-1", "nothing to do", time.Now()); err != nil {
		t.Fatal(err)
	}
	e.pty.submit(run.ID)
	report(working)
	after := report(waitingForInput)
	if after.Activity != domain.ActivityFinished || after.Review != domain.ReviewLater || after.NeedKey() != before.NeedKey() ||
		!after.ReviewChangedAt.Equal(*before.ReviewChangedAt) {
		t.Fatalf("run once answered = state %s, review %q; want the success its owner put off, unchanged", after.Activity, after.Review)
	}
}

// A waiting report left out of a finished session does not come back when
// it is retried after a question reopened the session.
func TestARetriedWaitingReportDoesNotCrossAReopening(t *testing.T) {
	t.Parallel()
	r := newReturnEnv(t)
	ctx := t.Context()
	r.start(t)
	if err := r.sched.FinishReported(ctx, r.lead, "lead-success", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the lead in Finished: review", func() bool { return r.read(t, r.db).AwaitsReview(false) })
	at := time.Now()
	wait := func() error {
		return r.sched.ReportWaiting(ctx, r.lead, "waiting-1", protocol.CoordWaitingForCI, "the old build", at)
	}
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	r.wantSuccess(t, 0)
	r.mail(t, r.peer(t), "question", "can you rename the flag?")
	waitFor(t, "the question to reopen the lead", func() bool { return r.read(t, r.db).Review == "" })
	if err := wait(); !errors.Is(err, coord.ErrReportSuperseded) {
		t.Fatalf("the retried waiting report = %v, want it superseded", err)
	}
	if reason := r.idleReason(r.lead); reason != "" {
		t.Fatalf("outcome %q after the retry, want none", reason)
	}
}

// The Enter that answers a permission prompt in a turn of a finished
// Standard session is no new work. A line submitted into that turn, or
// after it, is, also when the agent reports no start for it.
func TestAnsweringADialogDoesNotReopenASuccess(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// line is when a line that is no answer is submitted.
		line  string
		codex bool
	}{
		{name: "permission"}, {name: "codex approval", codex: true},
		{name: "then a line into the turn", line: "in turn"}, {name: "then a line into the codex turn", line: "in turn", codex: true},
		{name: "a line before the dialog", line: "before"}, {name: "then a line after the turn", line: "after"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newReportingEnv(t, nil)
			ctx := t.Context()
			run, _ := e.launchReporting(t)
			e.waitStoreStatus(t, run.ID, domain.RunRunning)
			report := func(r agentstatus.Report) *domain.Run {
				t.Helper()
				if err := e.sched.ReportAgentState(ctx, run.ID, r); err != nil {
					t.Fatal(err)
				}
				row, err := e.db.GetRun(ctx, run.ID)
				if err != nil {
					t.Fatal(err)
				}
				return row
			}
			if err := e.sched.FinishReported(ctx, run.ID, "done", domain.RunCompleted, time.Now()); err != nil {
				t.Fatal(err)
			}
			report(waitingForInput)
			if _, err := e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewLater, false); err != nil {
				t.Fatal(err)
			}
			e.sched.mu.Lock()
			entry := e.sched.runs[run.ID]
			entry.appServer, entry.serverTurn = tc.codex, tc.codex
			e.sched.mu.Unlock()
			working := agentstatus.Report{State: agentstatus.Working}
			report(working)
			if tc.line == "before" {
				e.pty.submit(run.ID)
			}
			if tc.codex {
				report(agentstatus.Report{State: agentstatus.Idle, Reason: appServerAskingReason})
				e.pty.submit(run.ID)
				report(working)
			} else {
				report(permissionInput("open"))
				e.pty.submit(run.ID)
				report(permissionInput("close"))
				report(working)
			}
			if tc.line == "in turn" {
				e.pty.submit(run.ID)
			}
			row := report(waitingForInput)
			if tc.line == "after" {
				e.pty.submit(run.ID)
				row = report(working)
			}
			want := domain.ReviewLater
			if tc.line != "" {
				want = ""
			}
			if row.Review != want {
				t.Fatalf("review = %q in state %s, want %q", row.Review, row.Activity, want)
			}
		})
	}
}

// What a person did in the turn that reports a Standard session's success
// and that is no waiting prompt, an answer to a dialog or a message that
// was not delivered, does not reopen it with a later turn of its own.
func TestWhatIsNoWaitingPromptLeavesASuccess(t *testing.T) {
	t.Parallel()
	question := func(op string) agentstatus.Report {
		return agentstatus.Report{InputUpdates: []domain.RunInputUpdate{{Operation: op, SessionID: "sess-1", Kind: "question", ID: "q1"}}}
	}
	for _, tc := range []struct {
		name string
		act  func(t *testing.T, e *testEnv, run domain.RunID, report func(agentstatus.Report))
	}{
		{"a question answered", func(_ *testing.T, e *testEnv, run domain.RunID, report func(agentstatus.Report)) {
			report(question("open"))
			e.pty.submit(run)
			report(question("close"))
		}},
		{"an approval no hook reported", func(_ *testing.T, e *testEnv, run domain.RunID, report func(agentstatus.Report)) {
			e.pty.submit(run)
			report(agentstatus.Report{State: agentstatus.Working})
		}},
		{"a message not delivered", func(t *testing.T, e *testEnv, run domain.RunID, _ func(agentstatus.Report)) {
			if _, err := e.sched.Inject(t.Context(), run, "mem-gone", domain.AgentPrompt{Text: "lost"}, false, nil); !errors.Is(err, domain.ErrPromptNotSent) {
				t.Fatalf("Inject by an unknown member = %v, want it not sent", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newReportingEnv(t, nil)
			ctx := t.Context()
			run, _ := e.launchReporting(t)
			e.waitStoreStatus(t, run.ID, domain.RunRunning)
			report := func(r agentstatus.Report) {
				t.Helper()
				if err := e.sched.ReportAgentState(ctx, run.ID, r); err != nil {
					t.Fatal(err)
				}
			}
			e.pty.submit(run.ID)
			report(agentstatus.Report{State: agentstatus.Working, TurnStart: true})
			tc.act(t, e, run.ID, report)
			if err := e.sched.FinishReported(ctx, run.ID, "done", domain.RunCompleted, time.Now()); err != nil {
				t.Fatal(err)
			}
			report(waitingForInput)
			if _, err := e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewLater, false); err != nil {
				t.Fatal(err)
			}
			report(agentstatus.Report{State: agentstatus.Working})
			report(waitingForInput)
			if row, err := e.db.GetRun(ctx, run.ID); err != nil || row.Activity != domain.ActivityFinished || row.Review != domain.ReviewLater {
				t.Fatalf("run after a turn of its own = %+v, %v; want the success its owner put off", row, err)
			}
		})
	}
}

// A Standard session whose agent reports nothing keeps its success through
// redraws after an Enter from before it. An Enter after it reopens the
// session, and a waiting report left out before that does not come back.
func TestAnUnreportedSuccessIsReopenedByALaterLine(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) {
		cfg.StallThreshold = time.Hour
		cfg.turnTail = time.Millisecond
	})
	ctx := t.Context()
	run, container := e.launchFake(t, "native follow-up")
	reported := time.Now().Add(-reportFinishDeadline)
	sess := e.pty.session(run.ID)
	sess.mu.Lock()
	sess.submitted = reported.Add(-time.Minute)
	sess.mu.Unlock()
	if err := e.sched.FinishReported(ctx, run.ID, "done", domain.RunCompleted, reported); err != nil {
		t.Fatal(err)
	}
	e.sched.finishOverdueReports()
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	redraw := func() {
		container.output("redraw\r\n")
		time.Sleep(5 * time.Millisecond)
		e.sched.checkStalls(ctx)
	}
	for range 5 {
		redraw()
	}
	if row, err := e.db.GetRun(ctx, run.ID); err != nil || !row.AwaitsReview(false) {
		t.Fatalf("run after redraws = %+v, %v; want Finished: review", row, err)
	}
	at := time.Now()
	wait := func() error {
		return e.sched.ReportWaiting(ctx, run.ID, "waiting-1", protocol.CoordWaitingForCI, "the old build", at)
	}
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	e.pty.submit(run.ID)
	waitFor(t, "the line to reopen the session", func() bool {
		redraw()
		row, err := e.db.GetRun(ctx, run.ID)
		return err == nil && row.Status == domain.RunRunning
	})
	if err := wait(); !errors.Is(err, coord.ErrReportSuperseded) {
		t.Fatalf("the retried waiting report = %v, want it superseded", err)
	}
}
