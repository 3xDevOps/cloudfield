package scheduler

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/children"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/coord"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/mirror"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// returnEnv is a lead's session with the real children and coordination
// services over the scheduler, whose wake admissions it records.
type returnEnv struct {
	*testEnv
	lead  domain.RunID
	kids  *children.Service
	svc   *coord.Service
	dir   string
	wakes chan domain.RunID
	// engine is the real git engine, nil over the fake one.
	engine *gitengine.Engine
}

func newReturnEnv(t *testing.T) *returnEnv {
	t.Helper()
	return newReturnEnvOver(t, nil)
}

// newReturnEnvOver is newReturnEnv over engine and the workspace repository
// seed makes, or over the fake git of the test environment.
func newReturnEnvOver(t *testing.T, engine *gitengine.Engine) *returnEnv {
	t.Helper()
	base := ""
	e, _ := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")), func(cfg *Config) {
		cfg.sleepAnyAgent = true
		cfg.Control = control.New(control.Config{})
		if engine != nil {
			cfg.Git = engine
			cfg.Bases = baseCaptureFunc(func(_ context.Context, ws domain.WorkspaceID, _ string) (mirror.CaptureResult, error) {
				return mirror.CaptureResult{WorkspaceID: ws, Commit: base, Branch: "main", CheckedAt: time.Now()}, nil
			})
		}
	})
	if engine != nil {
		repo, err := engine.InitWorkspaceRepo(t.Context(), e.ws.ID)
		if err != nil {
			t.Fatal(err)
		}
		work := t.TempDir()
		runGit(t, work, "init", "-q", "-b", "main")
		runGit(t, work, "commit", "-q", "--allow-empty", "-m", "seed")
		runGit(t, work, "push", "-q", repo, "main")
		base = runGit(t, work, "rev-parse", "HEAD")
	}
	lead := e.launchACP(t, "say pong")
	waitItems(t, e.sched, lead.ID, "the lead's first turn", turnEnded("end_turn", 1))
	e.waitStoreStatus(t, lead.ID, domain.RunNeedsAttention)
	dir, err := os.MkdirTemp("", "sr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return &returnEnv{testEnv: e, lead: lead.ID, dir: dir, wakes: make(chan domain.RunID, 8), engine: engine}
}

// sub adds a started subsession of the lead, live and unreported, or
// completed with a success report when reported is set.
func (r *returnEnv) sub(t *testing.T, purpose string, reported bool) domain.RunID {
	t.Helper()
	ctx := t.Context()
	reserved, _, err := r.db.ReserveChild(ctx, &domain.ChildReservation{
		ParentRunID: r.lead, RootRunID: r.lead, TreeKey: string(r.lead), WorkspaceID: r.ws.ID,
		OwnerID: r.member.ID, AccountID: r.member.ID, Harness: "fake", Mode: domain.LaunchACP, Purpose: purpose, Task: purpose,
		IdempotencyKey: purpose, RequestHash: purpose,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	sub := &domain.Run{ID: reserved.RunID, WorkspaceID: r.ws.ID, MemberID: r.member.ID, Task: purpose, Harness: "fake",
		Mode: domain.LaunchACP, Status: domain.RunNeedsAttention, Activity: domain.ActivityWaiting, StartedAt: &now}
	if reported {
		sub.Status, sub.Activity, sub.Reason, sub.FinishedAt = domain.RunCompleted, "", domain.ReportedSuccessReason, &now
	}
	if err = r.db.CreateRunWithID(ctx, sub); err != nil {
		t.Fatal(err)
	}
	if err = r.db.SetChildState(ctx, sub.ID, domain.ChildStarted, "", domain.ChildQueued); err != nil {
		t.Fatal(err)
	}
	if reported {
		if err = r.db.AppendCoordReport(ctx, &store.CoordReport{WorkspaceID: r.ws.ID, RunID: sub.ID, Outcome: store.CoordOutcomeSuccess,
			Summary: "done: " + purpose, IdempotencyKey: "done"}); err != nil {
			t.Fatal(err)
		}
	}
	return sub.ID
}

// start runs the children service and a coordination service the
// scheduler uses.
func (r *returnEnv) start(t *testing.T) {
	t.Helper()
	var git children.Git = noChildGit{}
	if r.engine != nil {
		git = r.engine
	}
	kids, err := children.New(children.Config{
		Store: r.db, Runs: r.sched, Git: git, AuthorizationMu: &ctxlock.Mutex{}, Bus: r.bus, Interval: 50 * time.Millisecond,
		Authorize: func(context.Context, store.Store, domain.MemberID, string, []domain.WorkspaceID) (domain.MemberID, error) {
			return r.member.ID, nil
		},
		Reopen: func(ctx context.Context, child *domain.Run, parent domain.RunID, check bool) error {
			if check {
				return nil
			}
			if !child.Status.Terminal() {
				return r.sched.Resume(ctx, child.ID, child.MemberID)
			}
			_, reopenErr := r.sched.ResumeSession(ctx, child.ID, child.MemberID, ResumeOptions{ForParent: parent})
			return reopenErr
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.kids = kids
	r.svc = r.newCoord(t, "coord")
	r.sched.UseCoordination(r.svc, filepath.Join(r.dir, "bin"))
	kids.SetMailer(r.svc)
	if err = kids.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kids.Close() })
}

func (r *returnEnv) newCoord(t *testing.T, name string) *coord.Service {
	t.Helper()
	svc, err := coord.New(coord.Config{Dir: filepath.Join(r.dir, name), Store: r.db, Mail: r.db, Bus: r.bus, Peers: noOverlaps{},
		Reports: r.sched, Children: r.kids, Waker: r.sched, MailWakes: r.sched.MailWakes, SuccessStands: r.sched.SuccessStands,
		Reopen: r.sched.Reopen,
		WakeAdmission: func(_ context.Context, run domain.RunID, dispatch func() error) error {
			r.wakes <- run
			return dispatch()
		}})
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func (r *returnEnv) read(t *testing.T, db *store.DB) *domain.Run {
	t.Helper()
	run, err := db.GetRun(t.Context(), r.lead)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

// wantSuccess fails unless the lead rests on its reported success with
// open subsessions open.
func (r *returnEnv) wantSuccess(t *testing.T, open int) *domain.Run {
	t.Helper()
	run := r.read(t, r.db)
	if run.Status != domain.RunNeedsAttention || run.Activity != domain.ActivityFinished || run.Reason != domain.ReportedSuccessReason ||
		run.Review != domain.ReviewReady || run.OpenSubsessions != open {
		t.Fatalf("lead = status %s, state %s, reason %q, review %q, open %d; want needs-attention, finished, %q, ready, %d open",
			run.Status, run.Activity, run.Reason, run.Review, run.OpenSubsessions, domain.ReportedSuccessReason, open)
	}
	return run
}

// close ends sub as a person's close does and waits for its end notice.
func (r *returnEnv) close(t *testing.T, sub domain.RunID) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := r.db.UpdateRunStatus(t.Context(), sub, domain.RunCompleted, "closed", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	r.kids.Kick()
	waitFor(t, "the end notice of "+string(sub), func() bool {
		c, err := r.db.GetChild(t.Context(), sub)
		return err == nil && c.EndNotified
	})
}

// wantNoWake fails if the lead ran more than turns turns or a wake was
// admitted, after the time a wake takes to start and end a turn.
func (r *returnEnv) wantNoWake(t *testing.T, turns int, what string) {
	t.Helper()
	time.Sleep(2 * time.Second)
	if n := countTurns(t, r.sched, r.lead); n != turns {
		t.Fatalf("lead ran %d turns after %s; want %d", n, what, turns)
	}
	select {
	case run := <-r.wakes:
		t.Fatalf("%s woke session %s", what, run)
	default:
	}
}

// wokenFor waits for a turn the server's wake started for unread mail.
func (r *returnEnv) wokenFor(t *testing.T, unread int) {
	t.Helper()
	want := protocol.CoordInboxContext(unread)
	want = want[:strings.Index(want, ".")]
	waitItems(t, r.sched, r.lead, "a wake for "+want, func(items []acphost.Item) bool {
		for _, it := range items {
			if it.Kind == acphost.KindMessage && it.Message.Role == "user" && strings.Contains(it.Message.Text, want) {
				return true
			}
		}
		return false
	})
}

// A lead whose success stands, with two subsessions a person reopened and
// then closed one by one, keeps its success: each end is mail that wakes
// it only once that success no longer stands. It waits for the one left
// after the first close and reads Finished: review after the last, a
// standing announced once, on this server and on another over the same
// store. A person's message then puts it back to work, and the end of
// that turn wakes it for both notices.
func TestASuccessOutlastsItsReopenedSubsessionsClosedByAPerson(t *testing.T) {
	t.Parallel()
	r := newReturnEnv(t)
	ctx := t.Context()
	subs := []domain.RunID{r.sub(t, "Rewrite the cart reducer", true), r.sub(t, "Port the payment form", true)}
	if err := r.sched.FinishReported(ctx, r.lead, "lead-success", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the lead in Finished: review", func() bool { return r.read(t, r.db).AwaitsReview(false) })
	// What a person's reopen leaves: the subsession live again, its report
	// set aside so its agent can report again.
	for _, sub := range subs {
		if err := r.db.SupersedeCoordTerminalReport(ctx, sub); err != nil {
			t.Fatal(err)
		}
		if _, err := r.db.UpdateRunStatus(ctx, sub, domain.RunNeedsAttention, "", domain.ActivityWaiting, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	r.start(t)
	waitFor(t, "the lead waiting for 2 subsessions", func() bool { return r.read(t, r.db).OpenSubsessions == 2 })
	waiting := r.wantSuccess(t, 2)
	if !waiting.WaitsForSubsessions(false) {
		t.Fatal("lead with 2 reopened subsessions does not wait for them")
	}

	for i, sub := range subs {
		r.close(t, sub)
		r.wantNoWake(t, 1, "close "+string(sub))
		r.wantSuccess(t, len(subs)-i-1)
	}

	back := r.read(t, r.db)
	if !back.AwaitsReview(false) {
		t.Fatal("lead after its last subsession ended is not in Finished: review")
	}
	if back.NeedKey() == waiting.NeedKey() || r.read(t, r.db).NeedKey() != back.NeedKey() {
		t.Fatalf("need key back = %q, waiting = %q; want one new standing that stays", back.NeedKey(), waiting.NeedKey())
	}
	unread, err := r.db.ListUnackedRunMessageIDs(ctx, r.lead, protocol.CoordMaxUnread)
	if err != nil || len(unread) != 2 {
		t.Fatalf("lead's unread mail %v, %v; want both end notices kept", unread, err)
	}
	for _, m := range unread {
		msg, getErr := r.db.GetRunMessage(ctx, m)
		if getErr != nil || !strings.Contains(msg.Body, "ended completed with no new final report: closed") {
			t.Fatalf("end notice %+v, %v; want an end with no new final report", msg, getErr)
		}
	}

	second, err := store.Open(filepath.Join(filepath.Dir(r.cfg.StateDir), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	if again := r.read(t, second); !again.AwaitsReview(false) || again.NeedKey() != back.NeedKey() {
		t.Fatalf("second server: awaits review %v, need key %q; want Finished: review under %q", again.AwaitsReview(false), again.NeedKey(), back.NeedKey())
	}
	r.newCoord(t, "coord-restarted").WakeIdle(r.lead)
	r.wantNoWake(t, 1, "a restarted coordination service's wake")
	r.wantSuccess(t, 0)

	if _, err = r.sched.Inject(ctx, r.lead, r.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
		t.Fatal(err)
	}
	r.wokenFor(t, 2)
}

// A success reported while its turn is still running, and the last
// subsession's end notice that arrives before that turn ends, leave the
// lead on the success: the turn's end and a later retry start no turn for
// the notice. A peer's question then wakes the lead for both messages.
func TestASubsessionEndBeforeTheSuccessTurnEndsStartsNoTurn(t *testing.T) {
	t.Parallel()
	r := newReturnEnv(t)
	ctx := t.Context()
	sub := r.sub(t, "Rewrite the cart reducer", false)
	r.start(t)
	waitFor(t, "the lead counting its subsession", func() bool { return r.read(t, r.db).OpenSubsessions == 1 })

	release := filepath.Join(r.dir, "release")
	if _, err := r.sched.Inject(ctx, r.lead, r.member.ID,
		domain.AgentPrompt{Text: "run while [ ! -e " + release + " ]; do sleep 0.05; done; echo released"}, false, nil); err != nil {
		t.Fatal(err)
	}
	r.waitAgentWorking(t, r.lead)
	if err := r.sched.FinishReported(ctx, r.lead, "lead-success", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	r.close(t, sub)
	if n := countTurns(t, r.sched, r.lead); n != 1 {
		t.Fatalf("lead ran %d turns before the success turn was released; want that turn still running", n)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitItems(t, r.sched, r.lead, "the success turn's end", func(items []acphost.Item) bool {
		return turnEnded("end_turn", 2)(items) && assistantSaid("released")(items)
	})
	r.wantNoWake(t, 2, "the success turn's end")
	r.wantSuccess(t, 0)
	r.svc.WakeIdle(r.lead)
	r.wantNoWake(t, 2, "a retried wake")
	if back := r.read(t, r.db); !back.AwaitsReview(false) {
		t.Fatal("lead is not in Finished: review")
	}

	r.mail(t, r.peer(t), store.RunMessageKindQuestion, "are you there")
	r.wokenFor(t, 2)
}

// peer adds another live session of the lead's member.
func (r *returnEnv) peer(t *testing.T) domain.RunID {
	t.Helper()
	id, err := store.NewRunID()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err = r.db.CreateRunWithID(t.Context(), &domain.Run{ID: id, WorkspaceID: r.ws.ID, MemberID: r.member.ID, Task: "peer", Harness: "fake",
		Mode: domain.LaunchACP, Status: domain.RunNeedsAttention, Activity: domain.ActivityWaiting, StartedAt: &now}); err != nil {
		t.Fatal(err)
	}
	return id
}

// mail stores a message from from in the lead's inbox and offers its wake.
func (r *returnEnv) mail(t *testing.T, from domain.RunID, kind store.RunMessageKind, body string) {
	t.Helper()
	if err := r.db.AppendRunMessage(t.Context(), &store.RunMessage{WorkspaceID: r.ws.ID, FromRun: from, ToRun: r.lead,
		Kind: kind, Body: body, IdempotencyKey: body}, protocol.CoordMaxUnread); err != nil {
		t.Fatal(err)
	}
	r.svc.WakeIdle(r.lead)
}

// A lead that reported success, whose owner put its review off, keeps both
// through a peer's message, through the whole turn one of its own waits
// starts, through the answered report of that turn and through a restarted
// coordination service. A peer's question then puts it back to work with
// the earlier message still unread, and it owes a report again.
func TestASuccessStandsUntilAQuestionReopensIt(t *testing.T) {
	t.Parallel()
	r := newReturnEnv(t)
	ctx := t.Context()
	r.start(t)
	if err := r.sched.FinishReported(ctx, r.lead, "lead-success", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the lead in Finished: review", func() bool { return r.read(t, r.db).AwaitsReview(false) })
	if _, err := r.sched.Review(ctx, r.lead, r.member.ID, protocol.RunReviewLater, false); err != nil {
		t.Fatal(err)
	}
	before := r.read(t, r.db)
	stands := func(when string) {
		t.Helper()
		now := r.read(t, r.db)
		if now.Status != before.Status || now.Activity != domain.ActivityFinished || now.Reason != before.Reason ||
			now.Review != domain.ReviewLater || now.NeedKey() != before.NeedKey() {
			t.Fatalf("lead %s = status %s, state %s, reason %q, review %q; want the success put off, unchanged", when, now.Status, now.Activity, now.Reason, now.Review)
		}
	}

	peer := r.peer(t)
	r.mail(t, peer, store.RunMessageKindMessage, "I merged my part")
	r.wantNoWake(t, 1, "a peer's message")
	stands("after a peer's message")

	sub := r.subscribe(t)
	r.mail(t, r.lead, store.RunMessageKindMessage, "wait:w1:succeeded")
	waitFor(t, "the wait's turn", func() bool { return countTurns(t, r.sched, r.lead) == 2 })
	if err := r.sched.ReportAnswered(ctx, r.lead, "answered-1", "nothing to do", time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the wait's turn to settle", func() bool { return !r.sched.acp.session(r.lead).State().TurnInFlight })
	stands("after a turn one of its waits started")
	if moved := r.runStatusEvents(sub, r.lead); len(moved) != 0 {
		t.Fatalf("status events %+v through the wait's turn, want none", moved)
	}
	<-r.wakes

	r.newCoord(t, "coord-restarted")
	r.mail(t, peer, store.RunMessageKindMessage, "and tidied up")
	time.Sleep(time.Second)
	stands("after a restart")

	r.mail(t, peer, store.RunMessageKindQuestion, "can you rename the flag?")
	waitFor(t, "the question to reopen the lead", func() bool {
		run := r.read(t, r.db)
		return run.Activity != domain.ActivityFinished && run.Review == ""
	})
	if reason := r.idleReason(r.lead); reason != "" {
		t.Fatalf("outcome %q kept after a question reached the agent, want none", reason)
	}
	if r.sched.SuccessStands(ctx, r.lead) {
		t.Fatal("the success still stands after a question")
	}
	unread, err := r.db.ListUnackedRunMessageIDs(ctx, r.lead, protocol.CoordMaxUnread)
	if err != nil || len(unread) != 4 {
		t.Fatalf("unread mail = %v, %v; want all 4 messages", unread, err)
	}
	r.sched.mu.Lock()
	entry := r.sched.runs[r.lead]
	entry.coordDir, entry.reportAsked = "x", time.Time{}
	owed := entry.reportOwed(time.Time{})
	r.sched.mu.Unlock()
	if !owed {
		t.Fatal("the reopened lead owes no report")
	}
}

// A person's message puts a lead whose success stands back to work.
func TestAPersonsMessageReopensASuccess(t *testing.T) {
	t.Parallel()
	r := newReturnEnv(t)
	ctx := t.Context()
	r.start(t)
	if err := r.sched.FinishReported(ctx, r.lead, "lead-success", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the lead in Finished: review", func() bool { return r.read(t, r.db).AwaitsReview(false) })
	if _, err := r.sched.Inject(ctx, r.lead, r.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the lead back at work", func() bool { return r.read(t, r.db).Review == "" })
	waitFor(t, "the person's turn to end", func() bool { return countTurns(t, r.sched, r.lead) == 2 })
	if err := r.sched.ReportAnswered(ctx, r.lead, "answered-1", "pong", time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the answer", func() bool { return r.read(t, r.db).Activity == domain.ActivityAnswered })
}

// A Standard session keeps its success through a turn no person or mail
// asked for, as one its background task starts, and through that turn's
// waiting and answered reports, also while a member only drafts a line. A
// line submitted after the success, or mail that reopens it, puts it back to
// work.
func TestAStandardSuccessStandsThroughItsOwnTurns(t *testing.T) {
	t.Parallel()
	for _, reopen := range []string{"typed", "mail"} {
		t.Run(reopen, func(t *testing.T) {
			t.Parallel()
			e := newReportingEnv(t, nil)
			ctx := t.Context()
			run, _ := e.launchReporting(t)
			e.waitStoreStatus(t, run.ID, domain.RunRunning)
			if err := e.sched.FinishReported(ctx, run.ID, "done", domain.RunCompleted, time.Now()); err != nil {
				t.Fatal(err)
			}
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
			working := agentstatus.Report{State: agentstatus.Working, TurnStart: true}
			if row := report(waitingForInput); !row.AwaitsReview(false) {
				t.Fatalf("reported run = %+v, want Finished: review", row)
			}
			sess := e.pty.session(run.ID)
			sess.mu.Lock()
			sess.typed, sess.draft = time.Now(), time.Now()
			sess.mu.Unlock()
			if row := report(working); !row.AwaitsReview(false) {
				t.Fatalf("run in a turn of its own = %+v, want Finished: review", row)
			}
			if err := e.sched.ReportWaiting(ctx, run.ID, "waiting", protocol.CoordWaitingForCI, "the build", time.Now()); err != nil {
				t.Fatal(err)
			}
			if err := e.sched.ReportAnswered(ctx, run.ID, "answered", "nothing to do", time.Now()); err != nil {
				t.Fatal(err)
			}
			if row := report(waitingForInput); !row.AwaitsReview(false) {
				t.Fatalf("run after a turn of its own = %+v, want Finished: review", row)
			}
			if reopen == "mail" {
				if err := e.sched.Reopen(run.ID, time.Now()); err != nil {
					t.Fatal(err)
				}
			} else {
				e.pty.submit(run.ID)
			}
			if row := report(working); row.Status != domain.RunRunning || row.Review != "" {
				t.Fatalf("run after it was reopened = %+v, want it running with no review", row)
			}
		})
	}
}

// A lead resting on its success with an unread end notice, whose agent's
// hook waits for mail on a server that has not yet recovered the lead, is
// not woken: with no scheduler entry the stored success decides.
func TestAHookWaitBeforeRecoveryKeepsAStoredSuccess(t *testing.T) {
	t.Parallel()
	r := newReturnEnv(t)
	ctx := t.Context()
	sub := r.sub(t, "Rewrite the cart reducer", false)
	r.start(t)
	waitFor(t, "the lead counting its subsession", func() bool { return r.read(t, r.db).OpenSubsessions == 1 })
	if err := r.sched.FinishReported(ctx, r.lead, "lead-success", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	r.close(t, sub)
	r.wantNoWake(t, 1, "close "+string(sub))
	before := r.wantSuccess(t, 0)

	r.sched.mu.Lock()
	entry := r.sched.runs[r.lead]
	delete(r.sched.runs, r.lead)
	r.sched.mu.Unlock()
	defer func() {
		r.sched.mu.Lock()
		r.sched.runs[r.lead] = entry
		r.sched.mu.Unlock()
	}()
	restarted := r.newCoord(t, "coord-restarted")
	if _, err := restarted.Provision(ctx, r.lead, nil); err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("unix", filepath.Join(r.dir, "coord-restarted", string(r.lead), coordtransport.SocketName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	var status protocol.CoordStatusResult
	if err = protocol.NewClient(conn).Call(protocol.MethodCoordHookStatus, protocol.CoordHookStatusParams{}, &status); err != nil {
		t.Fatal(err)
	}
	if !status.WaitSupported || status.WakeAdmitted || status.Unread != 0 {
		t.Fatalf("hook wait = wait supported %v, wake admitted %v, %d unread; want supported, no wake, the end notice left quiet",
			status.WaitSupported, status.WakeAdmitted, status.Unread)
	}
	select {
	case run := <-r.wakes:
		t.Fatalf("the hook wait admitted a wake of %s", run)
	default:
	}
	if after := r.wantSuccess(t, 0); after.NeedKey() != before.NeedKey() {
		t.Fatalf("need key %q after the hook wait, want %q", after.NeedKey(), before.NeedKey())
	}
}

// countTurns counts the turns run's agent ended.
func countTurns(t *testing.T, s *Scheduler, run domain.RunID) int {
	t.Helper()
	page, err := s.ACPHistory(run, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, it := range page.Items {
		if it.Kind == acphost.KindTurnEnd {
			n++
		}
	}
	return n
}
