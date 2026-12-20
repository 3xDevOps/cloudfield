package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/children"
	"github.com/3xDevOps/cloudfield/internal/coord"
	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// A lead whose success stands, with two subsessions a person reopened and
// then closed one by one, keeps its success: each end is mail it reads on
// its next turn, never a wake. It waits for the one left after the first
// close and reads Finished: review after the last, a standing announced
// once, on this server and on another over the same store.
func TestASuccessOutlastsItsReopenedSubsessionsClosedByAPerson(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")))
	ctx := t.Context()
	lead := e.launchACP(t, "say pong")
	waitItems(t, e.sched, lead.ID, "the lead's first turn", turnEnded("end_turn", 1))
	e.waitStoreStatus(t, lead.ID, domain.RunNeedsAttention)

	var subs []domain.RunID
	for i, purpose := range []string{"Rewrite the cart reducer", "Port the payment form"} {
		reserved, _, err := e.db.ReserveChild(ctx, &domain.ChildReservation{
			ParentRunID: lead.ID, RootRunID: lead.ID, TreeKey: string(lead.ID), WorkspaceID: e.ws.ID,
			OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "fake", Mode: domain.LaunchACP, Purpose: purpose, Task: purpose,
			IdempotencyKey: purpose, RequestHash: purpose,
		})
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		sub := &domain.Run{ID: reserved.RunID, WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: purpose, Harness: "fake",
			Mode: domain.LaunchACP, Status: domain.RunCompleted, Reason: domain.ReportedSuccessReason, StartedAt: &now, FinishedAt: &now}
		if err = e.db.CreateRunWithID(ctx, sub); err != nil {
			t.Fatal(err)
		}
		if err = e.db.SetChildState(ctx, sub.ID, domain.ChildStarted, "", domain.ChildQueued); err != nil {
			t.Fatal(err)
		}
		if err = e.db.AppendCoordReport(ctx, &store.CoordReport{WorkspaceID: e.ws.ID, RunID: sub.ID, Outcome: store.CoordOutcomeSuccess,
			Summary: "done " + string(rune('a'+i)), IdempotencyKey: "done"}); err != nil {
			t.Fatal(err)
		}
		subs = append(subs, sub.ID)
	}
	if err := e.sched.FinishReported(ctx, lead.ID, "lead-success", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the lead in Finished: review", func() bool {
		r, err := e.db.GetRun(ctx, lead.ID)
		return err == nil && r.AwaitsReview(false)
	})
	// What a person's reopen leaves: the subsession live again, its report
	// set aside so its agent can report again.
	for _, sub := range subs {
		if err := e.db.SupersedeCoordTerminalReport(ctx, sub); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.UpdateRunStatus(ctx, sub, domain.RunNeedsAttention, "", domain.ActivityWaiting, nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	kids, err := children.New(children.Config{
		Store: e.db, Runs: e.sched, Git: noChildGit{}, AuthorizationMu: &ctxlock.Mutex{}, Bus: e.bus, Interval: 50 * time.Millisecond,
		Authorize: func(context.Context, store.Store, domain.MemberID, string, []domain.WorkspaceID) (domain.MemberID, error) {
			return e.member.ID, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "sr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	wakes := make(chan domain.RunID, 8)
	newCoord := func(name string) *coord.Service {
		svc, newErr := coord.New(coord.Config{Dir: filepath.Join(dir, name), Store: e.db, Mail: e.db, Bus: e.bus, Peers: noOverlaps{},
			Reports: e.sched, Children: kids, Waker: e.sched, MailWakes: e.sched.MailWakes,
			WakeAdmission: func(_ context.Context, run domain.RunID, dispatch func() error) error {
				wakes <- run
				return dispatch()
			}})
		if newErr != nil {
			t.Fatal(newErr)
		}
		if newErr = svc.Start(ctx); newErr != nil {
			t.Fatal(newErr)
		}
		t.Cleanup(func() { _ = svc.Close() })
		return svc
	}
	svc := newCoord("coord")
	e.sched.UseCoordination(svc, filepath.Join(dir, "bin"))
	kids.SetMailer(svc)
	if err = kids.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kids.Close() })

	read := func(db *store.DB) *domain.Run {
		t.Helper()
		r, getErr := db.GetRun(ctx, lead.ID)
		if getErr != nil {
			t.Fatal(getErr)
		}
		return r
	}
	waitFor(t, "the lead waiting for 2 subsessions", func() bool { return read(e.db).OpenSubsessions == 2 })
	wantSuccess := func(open int) *domain.Run {
		t.Helper()
		r := read(e.db)
		if r.Status != domain.RunNeedsAttention || r.Activity != domain.ActivityFinished || r.Reason != domain.ReportedSuccessReason ||
			r.Review != domain.ReviewReady || r.OpenSubsessions != open {
			t.Fatalf("lead = status %s, state %s, reason %q, review %q, open %d; want needs-attention, finished, %q, ready, %d open",
				r.Status, r.Activity, r.Reason, r.Review, r.OpenSubsessions, domain.ReportedSuccessReason, open)
		}
		return r
	}
	waiting := wantSuccess(2)
	if !waiting.WaitsForSubsessions(false) {
		t.Fatal("lead with 2 reopened subsessions does not wait for them")
	}

	for i, sub := range subs {
		now := time.Now().UTC()
		if _, err = e.db.UpdateRunStatus(ctx, sub, domain.RunCompleted, "closed", "", nil, &now); err != nil {
			t.Fatal(err)
		}
		kids.Kick()
		waitFor(t, "the end notice of "+string(sub), func() bool {
			c, getErr := e.db.GetChild(ctx, sub)
			return getErr == nil && c.EndNotified
		})
		// A wake would start and end a turn within this window.
		time.Sleep(2 * time.Second)
		wantSuccess(len(subs) - i - 1)
		if turns := countTurns(t, e.sched, lead.ID); turns != 1 {
			t.Fatalf("lead ran %d turns after close %d; want only its first", turns, i+1)
		}
		select {
		case run := <-wakes:
			t.Fatalf("close %d woke session %s; want the notice kept for the lead's next turn", i+1, run)
		default:
		}
	}

	back := read(e.db)
	if !back.AwaitsReview(false) {
		t.Fatal("lead after its last subsession ended is not in Finished: review")
	}
	if back.NeedKey() == waiting.NeedKey() || read(e.db).NeedKey() != back.NeedKey() {
		t.Fatalf("need key back = %q, waiting = %q; want one new standing that stays", back.NeedKey(), waiting.NeedKey())
	}
	unread, err := e.db.ListUnackedRunMessageIDs(ctx, lead.ID, protocol.CoordMaxUnread)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := e.db.ListQuietRunMessageIDs(ctx, unread)
	if err != nil || len(unread) != 2 || len(listed) != 2 {
		t.Fatalf("lead's unread mail %v, quiet %v, %v; want both end notices kept, unread and quiet", unread, listed, err)
	}

	second, err := store.Open(filepath.Join(filepath.Dir(e.cfg.StateDir), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	if again := read(second); !again.AwaitsReview(false) || again.NeedKey() != back.NeedKey() {
		t.Fatalf("second server: awaits review %v, need key %q; want Finished: review under %q", again.AwaitsReview(false), again.NeedKey(), back.NeedKey())
	}
	restarted := newCoord("coord-restarted")
	restarted.WakeIdle(lead.ID)
	select {
	case run := <-wakes:
		t.Fatalf("a restarted coordination service woke %s for the kept notices", run)
	case <-time.After(2 * time.Second):
	}
	wantSuccess(0)

	// The lead's next turn, here a person's message, finds both notices
	// unread in its inbox.
	if _, err = e.sched.Inject(ctx, lead.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, lead.ID, "the lead's next turn", turnEnded("end_turn", 2))
	inbox, rpcErr := svc.Inbox(ctx, lead.ID, protocol.CoordInboxParams{})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	for _, sub := range subs {
		found := false
		for _, m := range inbox.Messages {
			found = found || m.FromRunID == string(sub) && strings.Contains(m.Body, "ended completed with no final report since it was reopened: closed")
		}
		if !found {
			t.Fatalf("lead's inbox on its next turn = %+v; want the end notice of %s", inbox.Messages, sub)
		}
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
