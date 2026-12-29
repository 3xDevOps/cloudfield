package scheduler

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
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
// a redraw now and then. Output that goes on, or a file change, shows work,
// such as a prompt queued before the report, and reopens it, unless a
// notice's turn explains it. A waiting report left out before the
// reopening does not come back.
func TestWorkReopensASuccessNoStatusExplains(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		notice, line  bool
		every         time.Duration
		file, reopens bool
	}{
		{name: "redraws now and then", every: 40 * time.Millisecond},
		{name: "output that goes on", every: 2 * time.Millisecond, reopens: true},
		{name: "a file change", file: true, reopens: true},
		{name: "a notice's turn", notice: true, every: 2 * time.Millisecond},
		{name: "a line in a notice's turn", notice: true, line: true, every: 2 * time.Millisecond, reopens: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, func(cfg *Config) {
				cfg.StallThreshold = time.Hour
				cfg.turnTail = time.Millisecond
			})
			// The poll loop itself is not started for this long; the test
			// polls, and output counts as going on within 20 ms.
			e.sched.cfg.PollInterval = 10 * time.Millisecond
			ctx := t.Context()
			run, container := e.launchFake(t, "queued follow-up")
			reported := time.Now().Add(-reportFinishDeadline)
			if err := e.sched.FinishReported(ctx, run.ID, "done", domain.RunCompleted, reported); err != nil {
				t.Fatal(err)
			}
			e.sched.finishOverdueReports()
			e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
			at := time.Now()
			wait := func() error {
				return e.sched.ReportWaiting(ctx, run.ID, "waiting-1", protocol.CoordWaitingForCI, "the old build", at)
			}
			if err := wait(); err != nil {
				t.Fatal(err)
			}
			if tc.notice {
				if err := e.sched.KeepSuccess(run.ID, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			if tc.line {
				e.pty.submit(run.ID)
			}
			time.Sleep(5 * time.Millisecond)
			for range 6 {
				if tc.file {
					e.git.mu.Lock()
					e.git.lastFile[run.ID] = time.Now()
					e.git.mu.Unlock()
				} else {
					container.output("work\r\n")
				}
				e.sched.checkStalls(ctx)
				time.Sleep(tc.every)
			}
			row, err := e.db.GetRun(ctx, run.ID)
			if err != nil || (row.Review == "") != tc.reopens {
				t.Fatalf("run = %s, state %s, review %q, %v; want it reopened: %v", row.Status, row.Activity, row.Review, err, tc.reopens)
			}
			if !tc.reopens {
				return
			}
			if err := wait(); !errors.Is(err, coord.ErrReportSuperseded) {
				t.Fatalf("the retried waiting report = %v, want it superseded", err)
			}
		})
	}
}

// An Enter in the reporting turn that may have queued a prompt reopens the
// success with the next turn, though it may have answered an approval no
// hook reported: a person's work is not left under a success. So does a
// turn after a restart, which forgets lines, unless a notice started it.
func TestADoubtfulLineReopensASuccess(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                    string
		line, restarted, notice bool
		reopens                 bool
	}{
		{name: "a line that may wait", line: true, reopens: true},
		{name: "a turn after a restart", restarted: true, reopens: true},
		{name: "a notice's turn after a restart", restarted: true, notice: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newReportingEnv(t, nil)
			ctx := t.Context()
			run, _ := e.launchReporting(t)
			e.waitStoreStatus(t, run.ID, domain.RunRunning)
			sched := e.sched
			report := func(r agentstatus.Report) {
				t.Helper()
				if err := sched.ReportAgentState(ctx, run.ID, r); err != nil {
					t.Fatal(err)
				}
			}
			report(agentstatus.Report{State: agentstatus.Working, TurnStart: true})
			if tc.line {
				e.pty.submit(run.ID)
			}
			if err := sched.FinishReported(ctx, run.ID, "done", domain.RunCompleted, time.Now()); err != nil {
				t.Fatal(err)
			}
			report(waitingForInput)
			if tc.restarted {
				if err := e.sched.Close(); err != nil {
					t.Fatal(err)
				}
				sched = e.newScheduler(t, e.rt, newFakePTY())
				startScheduler(t, sched)
				waitFor(t, "the recovered session", func() bool {
					sched.mu.Lock()
					defer sched.mu.Unlock()
					return sched.runs[run.ID] != nil
				})
			}
			if tc.notice {
				if err := sched.KeepSuccess(run.ID, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			report(agentstatus.Report{State: agentstatus.Working})
			row, err := e.db.GetRun(ctx, run.ID)
			if err != nil || (row.Review == "") != tc.reopens {
				t.Fatalf("run in the next turn = %s, review %q, %v; want it reopened: %v", row.Status, row.Review, err, tc.reopens)
			}
		})
	}
}

// A turn that fails under a success its owner put off shows the failure,
// and the next that ends well shows the success as put off again, also over
// a restart. Work asked for in between drops the choice with the success.
func TestAFailedTurnKeepsReviewLater(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		restarted, line bool
	}{{name: "next turn"}, {name: "after a restart", restarted: true}, {name: "after new work", line: true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newReportingEnv(t, nil)
			ctx := t.Context()
			run, _ := e.launchReporting(t)
			e.waitStoreStatus(t, run.ID, domain.RunRunning)
			sched, pty := e.sched, e.pty
			report := func(r agentstatus.Report) *domain.Run {
				t.Helper()
				if err := sched.ReportAgentState(ctx, run.ID, r); err != nil {
					t.Fatal(err)
				}
				row, err := e.db.GetRun(ctx, run.ID)
				if err != nil {
					t.Fatal(err)
				}
				return row
			}
			working := agentstatus.Report{State: agentstatus.Working}
			success := func(id string) {
				t.Helper()
				if err := sched.FinishReported(ctx, run.ID, id, domain.RunCompleted, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			success("done")
			report(waitingForInput)
			if _, err := sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewLater, false); err != nil {
				t.Fatal(err)
			}
			report(working)
			if row := report(agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonFailed}); row.Activity != domain.ActivityFailed || row.Review != "" {
				t.Fatalf("run after a failed turn = state %s, review %q; want failed", row.Activity, row.Review)
			}
			if tc.restarted {
				if err := e.sched.Close(); err != nil {
					t.Fatal(err)
				}
				pty = newFakePTY()
				sched = e.newScheduler(t, e.rt, pty)
				startScheduler(t, sched)
				waitFor(t, "the recovered session", func() bool {
					sched.mu.Lock()
					defer sched.mu.Unlock()
					return sched.runs[run.ID] != nil
				})
			}
			sub := e.subscribe(t)
			want := domain.ReviewLater
			if tc.line {
				pty.submit(run.ID)
				report(working)
				success("done-again")
				want = domain.ReviewReady
			} else {
				if err := sched.KeepSuccess(run.ID, time.Now()); err != nil {
					t.Fatal(err)
				}
				report(working)
			}
			if row := report(waitingForInput); row.Activity != domain.ActivityFinished || row.Review != want {
				t.Fatalf("run after a turn that ended well = state %s, review %q; want finished, %q", row.Activity, row.Review, want)
			}
			if !tc.line {
				for _, p := range e.runStatusEvents(sub, run.ID) {
					if p.Review == domain.ReviewReady {
						t.Fatalf("event %+v announced a success its owner put off", p)
					}
				}
			}
		})
	}
}

// A finished session whose agent works on, before anything reopened it, is
// at work for all that would sleep, stop, switch or bulk-close it, and is
// free again once that turn ends. A person's own close still ends it.
func TestATurnUnderASuccessIsAtWork(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"working", "asking", "a notice's turn unreported"} {
		t.Run(state, func(t *testing.T) {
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
			if err := e.sched.FinishReported(ctx, run.ID, "done", domain.RunCompleted, time.Now()); err != nil {
				t.Fatal(err)
			}
			report(waitingForInput)
			var began time.Time
			works := func(want bool) {
				t.Helper()
				if at, ok := e.sched.CurrentTurn(run.ID); ok != want || ok && at.Before(began) {
					t.Fatalf("CurrentTurn = %v, %v; want in a turn %v, since %v", at, ok, want, began)
				}
				e.sched.mu.Lock()
				entry := e.sched.runs[run.ID]
				busy := e.sched.factsLocked(entry, 0).busy
				under := e.sched.worksUnderSuccessLocked(entry)
				e.sched.mu.Unlock()
				if (busy != "") != want || under != want || e.sched.turnPending(entry) != want || e.sched.agentAtWork(entry) != want {
					t.Fatalf("busy %q, works %v, turn pending %v, at work %v; want all %v", busy, under, e.sched.turnPending(entry), e.sched.agentAtWork(entry), want)
				}
			}
			works(false)
			began = time.Now().UTC().Truncate(time.Microsecond)
			switch state {
			case "working":
				report(agentstatus.Report{State: agentstatus.Working})
			case "asking":
				e.sched.mu.Lock()
				e.sched.runs[run.ID].appServer, e.sched.runs[run.ID].serverTurn = true, true
				e.sched.mu.Unlock()
				report(agentstatus.Report{State: agentstatus.Working})
				report(agentstatus.Report{State: agentstatus.Idle, Reason: appServerAskingReason})
			default:
				e.sched.mu.Lock()
				e.sched.runs[run.ID].reporter = harness.ReporterNone
				e.sched.mu.Unlock()
				if err := e.sched.KeepSuccess(run.ID, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			if row, err := e.db.GetRun(ctx, run.ID); err != nil || !row.AwaitsReview(false) && state != "asking" {
				t.Fatalf("run = %+v, %v; want it still in Finished: review", row, err)
			}
			works(true)
			awaiting := []domain.RunReview{domain.ReviewReady, domain.ReviewLater}
			bulk := func() error {
				_, err := e.sched.ReviewFinished(ctx, run.ID, e.member.ID, awaiting, func(bool) error { return nil })
				return err
			}
			if err := bulk(); !errors.Is(err, ErrWorksOn) {
				t.Fatalf("Mark all complete of a working session = %v, want ErrWorksOn", err)
			}
			if state == "working" {
				report(waitingForInput)
				works(false)
				if err := bulk(); err != nil {
					t.Fatalf("Mark all complete once the turn ended: %v", err)
				}
				return
			}
			if _, err := e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewComplete, false); err != nil {
				t.Fatalf("a person's own Mark complete: %v", err)
			}
		})
	}
}

// Once the owner marks a success not finished, or a real line goes into
// its Codex turn, while that turn runs, its waiting or answered report
// counts and a report is owed again, before the agent's next state.
func TestAReportAfterAReopeningMidTurnCounts(t *testing.T) {
	t.Parallel()
	for _, by := range []string{"not yet", "line"} {
		t.Run(by, func(t *testing.T) {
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
			e.sched.mu.Lock()
			entry := e.sched.runs[run.ID]
			entry.appServer, entry.serverTurn, entry.coordDir = true, true, "x"
			e.sched.mu.Unlock()
			report(agentstatus.Report{State: agentstatus.Working})
			owed := func() bool {
				submitted := e.pty.Submitted(ptyhost.RunSession(run.ID))
				e.sched.mu.Lock()
				defer e.sched.mu.Unlock()
				return entry.reportOwed(submitted)
			}
			if owed() {
				t.Fatal("a turn under a standing success owes a report")
			}
			want := domain.ActivityAnswered
			if by == "not yet" {
				if _, err := e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewNotYet, false); err != nil {
					t.Fatal(err)
				}
				want = domain.ActivityWaitingCI
			} else {
				e.pty.submit(run.ID)
			}
			if !owed() {
				t.Fatal("the reopened turn owes no report")
			}
			var err error
			if by == "not yet" {
				err = e.sched.ReportWaiting(ctx, run.ID, "waiting-1", protocol.CoordWaitingForCI, "the build", time.Now())
			} else {
				err = e.sched.ReportAnswered(ctx, run.ID, "answered-1", "renamed", time.Now())
			}
			if err != nil {
				t.Fatal(err)
			}
			if row := report(waitingForInput); row.Activity != want {
				t.Fatalf("run after the turn = state %s, reason %q; want %s", row.Activity, row.Reason, want)
			}
		})
	}
}

// Work handed to an agent that reports no status during a notice's turn is
// what its output is for from then on. The session is at work at once, so
// no bulk close ends it, and shows it with the output that follows.
func TestANoticeExplainsNoLaterWork(t *testing.T) {
	t.Parallel()
	for _, by := range []string{"mail", "not yet"} {
		t.Run(by, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, func(cfg *Config) {
				cfg.StallThreshold = time.Hour
				cfg.turnTail = time.Millisecond
			})
			ctx := t.Context()
			run, container := e.launchFake(t, "a wait, then a question")
			if err := e.sched.FinishReported(ctx, run.ID, "done", domain.RunCompleted, time.Now().Add(-reportFinishDeadline)); err != nil {
				t.Fatal(err)
			}
			e.sched.finishOverdueReports()
			e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
			if err := e.sched.KeepSuccess(run.ID, time.Now()); err != nil {
				t.Fatal(err)
			}
			poll := func() *domain.Run {
				t.Helper()
				time.Sleep(3 * time.Millisecond)
				container.output("work\r\n")
				e.sched.checkStalls(ctx)
				row, err := e.db.GetRun(ctx, run.ID)
				if err != nil {
					t.Fatal(err)
				}
				return row
			}
			for range 3 {
				if row := poll(); !row.AwaitsReview(false) {
					t.Fatalf("run in the notice's turn = %s, review %q; want Finished: review", row.Status, row.Review)
				}
			}
			if by == "mail" {
				if err := e.sched.Reopen(run.ID, time.Now()); err != nil {
					t.Fatal(err)
				}
			} else if _, err := e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewNotYet, false); err != nil {
				t.Fatal(err)
			}
			_, err := e.sched.ReviewFinished(ctx, run.ID, e.member.ID, []domain.RunReview{domain.ReviewReady, domain.ReviewLater, ""},
				func(bool) error { return nil })
			if !errors.Is(err, ErrWorksOn) {
				t.Fatalf("Mark all complete just after new work = %v, want ErrWorksOn", err)
			}
			var row *domain.Run
			for range 4 {
				row = poll()
			}
			if row.Status != domain.RunRunning || row.Review != "" {
				t.Fatalf("run whose agent works on = %s, state %s, review %q; want it running", row.Status, row.Activity, row.Review)
			}
		})
	}
}
