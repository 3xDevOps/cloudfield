package watch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// conversation records what is written into assistant conversations. While
// stall is set, writes wait for their context to end.
type conversation struct {
	mu      sync.Mutex
	notices []AssistantNotice
	stall   bool
	// toast, when set, is the error raising each notice's toast returns.
	toast error
}

func (c *conversation) Transcribe(ctx context.Context, _ domain.MemberID, n AssistantNotice) error {
	c.mu.Lock()
	stall := c.stall
	c.mu.Unlock()
	if stall {
		<-ctx.Done()
		return ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.notices = append(c.notices, n)
	if c.toast != nil {
		return fmt.Errorf("%w: %w", ErrNotAnnounced, c.toast)
	}
	return nil
}

func (c *conversation) written() []AssistantNotice {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]AssistantNotice(nil), c.notices...)
}

func deliveryOf(n *store.WatchNotification, channel string) store.WatchDelivery {
	for _, d := range n.Deliveries {
		if d.Channel == channel {
			return d
		}
	}
	return store.WatchDelivery{}
}

func (h *harness) follow(member *domain.Member, run *domain.Run) protocol.Watch {
	h.t.Helper()
	res, err := h.svc.Follow(h.ctx, member.ID, run.ID)
	if err != nil {
		h.t.Fatalf("Follow: %v", err)
	}
	return res.Watch
}

func TestAssistantWatchWritesNewsToTheConversationAndPushesOnlyWhatTheRunDoesNot(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.notifyAll(h.ada)
	h.assistant = &conversation{}
	_ = h.svc.Close()
	h.start()
	talk := h.assistant.(*conversation)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login redirect")

	// The assistant writes to a run that stands in a question: it has just
	// answered it, so that question is no news.
	h.runs.ask(run.ID, "q1", "Which region?")
	w := h.follow(h.ada, run)
	if w.Source != protocol.WatchSourceAssistant || w.State != protocol.WatchActive {
		t.Fatalf("watch = %+v, want an active assistant watch", w)
	}
	if again := h.follow(h.ada, run); again.ID != w.ID {
		t.Fatalf("following again made watch %s, want %s kept", again.ID, w.ID)
	}
	// A watch Ada paused stays paused when the assistant acts on the run.
	paused, resumed := true, false
	if _, err := h.svc.Update(h.ctx, h.ada.ID, protocol.WatchUpdateParams{WatchID: w.ID, Paused: &paused}); err != nil {
		t.Fatal(err)
	}
	if again := h.follow(h.ada, run); again.ID != w.ID || again.State != protocol.WatchPaused {
		t.Fatalf("following a paused watch = %+v, want %s left paused", again, w.ID)
	}
	if _, err := h.svc.Update(h.ctx, h.ada.ID, protocol.WatchUpdateParams{WatchID: w.ID, Paused: &resumed}); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if got := h.notices(w.ID); len(got) != 0 {
		t.Fatalf("notices for the standing question = %q, want none", bodies(got))
	}

	h.runs.ask(run.ID, "q2", "Deploy to staging first?")
	h.publish(run.ID, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	h.eventually("the assistant delivery", func() bool {
		n := h.notices(w.ID)
		return len(n) == 1 && deliveryOf(n[0], protocol.WatchChannelAssistant).Status == protocol.WatchStatusDelivered
	})
	h.settle()
	written := talk.written()
	if len(written) != 1 || written[0].Condition != protocol.WatchNeedsYou || written[0].Body != "Question: Deploy to staging first?" ||
		written[0].RunID != run.ID || written[0].WatchLink != WatchLink(w.ID) || written[0].Title != "Fix the login redirect" {
		t.Fatalf("written = %+v, want the new question once with the watch link", written)
	}
	note := h.notices(w.ID)[0]
	if d := deliveryOf(note, protocol.WatchChannelInApp); d.Status != protocol.WatchStatusDelivered {
		t.Fatalf("in-app = %+v, want delivered", d)
	}
	if d := pushOf(note); d.Status != protocol.WatchStatusSkipped || phone.received.Load() != 0 {
		t.Fatalf("push = %+v with %d received, want skipped: the run's own notification pushed Ada", d, phone.received.Load())
	}

	// An automatic follow keeps the end in the conversation only.
	h.runs.answer(run.ID)
	h.status(run, domain.RunAbandoned, "", "closed")
	h.eventually("the end in the conversation", func() bool { return len(talk.written()) == 2 })
	if d := pushOf(h.notices(w.ID)[1]); d.Status != protocol.WatchStatusSkipped || phone.received.Load() != 0 {
		t.Fatalf("automatic finish push = %+v, %d received", d, phone.received.Load())
	}
	if last := talk.written()[1]; last.Condition != protocol.WatchFinished || last.Body != "Closed as abandoned" || !last.Quiet {
		t.Fatalf("last written = %+v, want the end", last)
	}
	h.eventually("the watch to be done", func() bool { return h.watchState(w.ID).State == protocol.WatchDone })
}

func TestAssistantRequestOnAFollowAnnouncesTheFinishOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.notifyAll(h.ada)
	talk := &conversation{}
	h.assistant = talk
	_ = h.svc.Close()
	h.start()
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login redirect")
	w := h.follow(h.ada, run)
	for range 2 {
		res, err := h.svc.Create(h.ctx, h.ada.ID, protocol.WatchCreateParams{Target: runTarget(run), Source: protocol.WatchSourceAssistant})
		if err != nil || res.Watch.ID != w.ID || !res.Watch.Adopted {
			t.Fatalf("assistant request = %+v, %v; want follow %s adopted", res.Watch, err, w.ID)
		}
	}
	h.status(run, domain.RunCompleted, "", "")
	h.eventually("the requested finish", func() bool {
		return h.pushStatus(w.ID) == protocol.WatchStatusDelivered && len(talk.written()) > 0
	})
	h.settle()
	if got := talk.written(); len(got) != 1 || got[0].Quiet || got[0].Condition != protocol.WatchFinished || phone.received.Load() != 1 {
		t.Fatalf("notices = %+v, pushes = %d; want one announced finish", got, phone.received.Load())
	}
}

func TestOnlyTheRequestedWatchPushesTheOwnersReportedFinish(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.notifyAll(h.ada)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login redirect")
	requested := h.watch(h.ada, runTarget(run)).Watch
	h.clock.advance(time.Minute)
	auto := h.follow(h.ada, run)
	res, err := h.svc.Create(h.ctx, h.ada.ID, protocol.WatchCreateParams{Target: runTarget(run), Source: protocol.WatchSourceAssistant})
	if err != nil || res.Watch.ID != requested.ID {
		t.Fatalf("assistant request = %+v, %v; want the existing requested watch %s", res.Watch, err, requested.ID)
	}
	if _, err := h.db.FinishRunReported(h.ctx, run.ID, domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	h.publish(run.ID, events.RunStatusPayload{To: domain.RunNeedsAttention, Activity: domain.ActivityFinished, OutcomeUnseen: true})
	h.eventually("the requested finish", func() bool {
		return h.pushStatus(requested.ID) == protocol.WatchStatusDelivered && h.pushStatus(auto.ID) == protocol.WatchStatusSkipped
	})
	if got := phone.received.Load(); got != 1 {
		t.Fatalf("got %d pushes; want only the requested finish", got)
	}
	old := h.notices(auto.ID)[0]
	if why, err := h.svc.DigestSource().Stale(h.ctx, &store.DigestItem{MemberID: h.ada.ID, Key: old.ID}); err != nil || why == "" {
		t.Fatalf("queued automatic finish: stale %q, %v; want it dropped", why, err)
	}
}

func TestAnOwnersNeedWithNoDeviceHasNoDestination(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	run := h.run(h.ada, "Fix the login redirect")
	w := h.watch(h.ada, runTarget(run)).Watch
	h.runs.ask(run.ID, "q1", "Deploy to staging first?")
	h.publish(run.ID, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	h.eventually("the need", func() bool { return len(h.notices(w.ID)) == 1 })
	if d := pushOf(h.notices(w.ID)[0]); d.Status != protocol.WatchStatusNoDestination {
		t.Fatalf("push = %+v, want no_destination: Ada has no device, so nothing pushed her", d)
	}
}

func TestAssistantNoticeCutShortByAStopIsWrittenAfterTheRestart(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	stalled := &conversation{stall: true}
	h.assistant = stalled
	_ = h.svc.Close()
	h.start()
	run := h.run(h.bob, "Rotate the keys")
	w := h.follow(h.ada, run)

	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: no credentials")
	h.eventually("the notice", func() bool { return len(h.notices(w.ID)) == 1 })
	h.settle()
	_ = h.svc.Close()
	if d := deliveryOf(h.notices(w.ID)[0], protocol.WatchChannelAssistant); d.Status != protocol.WatchStatusPending {
		t.Fatalf("assistant delivery after the stop = %+v, want pending", d)
	}

	talk := &conversation{}
	h.assistant = talk
	h.start()
	h.eventually("the delivery after the restart", func() bool {
		return deliveryOf(h.notices(w.ID)[0], protocol.WatchChannelAssistant).Status == protocol.WatchStatusDelivered
	})
	h.settle()
	if got := talk.written(); len(got) != 1 || got[0].Body != "Blocked: no credentials" {
		t.Fatalf("written after the restart = %+v, want the need once", got)
	}
	// Bob's run: Ada is not its owner, so the watch pushes her.
	if d := pushOf(h.notices(w.ID)[0]); d.Status == protocol.WatchStatusSkipped {
		t.Fatalf("push = %+v, want it not skipped for a run Ada does not own", d)
	}
}

func TestOnlyAssistantWatchesWriteToTheConversation(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.assistant = &conversation{}
	_ = h.svc.Close()
	h.start()
	run := h.run(h.bob, "Audit the logs")
	w := h.watch(h.ada, runTarget(run)).Watch
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: x")
	h.eventually("the notice", func() bool { return len(h.notices(w.ID)) == 1 })
	h.settle()
	if d := deliveryOf(h.notices(w.ID)[0], protocol.WatchChannelAssistant); d.Channel != "" {
		t.Fatalf("dashboard watch has an assistant delivery %+v", d)
	}
	if got := h.assistant.(*conversation).written(); len(got) != 0 {
		t.Fatalf("written = %+v, want nothing", got)
	}
}

func TestAssistantWatchIsItsOwnBesideADashboardWatch(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.assistant = &conversation{}
	_ = h.svc.Close()
	h.start()
	run := h.run(h.bob, "Write the changelog")
	dashboard := h.watch(h.ada, runTarget(run)).Watch
	w := h.follow(h.ada, run)
	if w.ID == dashboard.ID || w.Source != protocol.WatchSourceAssistant {
		t.Fatalf("assistant watch = %+v, want its own beside the dashboard's %s", w, dashboard.ID)
	}
	h.status(run, domain.RunCompleted, "", "")
	h.eventually("the end in the conversation", func() bool { return len(h.assistant.(*conversation).written()) == 1 })
	h.eventually("the dashboard watch's end", func() bool { return len(h.notices(dashboard.ID)) == 1 })
	h.settle()
	if got := h.notices(w.ID); len(got) != 1 || got[0].Body != "Completed" {
		t.Fatalf("assistant watch notices = %q, want the end", bodies(got))
	}
	if got := h.notices(dashboard.ID); len(got) != 1 || deliveryOf(got[0], protocol.WatchChannelAssistant).Channel != "" {
		t.Fatalf("dashboard watch notices = %+v, want the end without an assistant delivery", got)
	}
}

func TestAssistantRequestForADashboardWatchWritesItsNoticesToTheConversation(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.assistant = &conversation{}
	_ = h.svc.Close()
	h.start()
	run := h.run(h.bob, "Tidy the fixtures")
	dashboard := h.watch(h.ada, runTarget(run)).Watch
	res, err := h.svc.Create(h.ctx, h.ada.ID, protocol.WatchCreateParams{Target: runTarget(run), Source: protocol.WatchSourceAssistant})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if w := res.Watch; w.ID != dashboard.ID || w.Source != protocol.WatchSourceAssistant {
		t.Fatalf("assistant request = %+v, want watch %s as an assistant watch", w, dashboard.ID)
	}
	if w := h.follow(h.ada, run); w.ID != dashboard.ID {
		t.Fatalf("follow = %s, want the same watch %s", w.ID, dashboard.ID)
	}
	h.status(run, domain.RunCompleted, "", "")
	h.eventually("the end in the conversation", func() bool { return len(h.assistant.(*conversation).written()) == 1 })
	h.settle()
	if got := h.assistant.(*conversation).written(); len(got) != 1 {
		t.Fatalf("written = %+v, want one notice", got)
	}
	if got := h.notices(dashboard.ID); len(got) != 1 || deliveryOf(got[0], protocol.WatchChannelAssistant).Channel == "" {
		t.Fatalf("notices = %+v, want the end with an assistant delivery", got)
	}
}

func TestOwnersRunNotificationCoversOnlyWhatItPushes(t *testing.T) {
	t.Parallel()
	w := &store.Watch{MemberID: "ada"}
	started := time.Now()
	before := started.Add(-time.Minute)
	own := func(edit func(*domain.Run)) *domain.Run {
		r := &domain.Run{MemberID: "ada", Review: domain.ReviewReady}
		if edit != nil {
			edit(r)
		}
		return r
	}
	need := Notice{Condition: protocol.WatchNeedsYou, Key: "status:x"}
	reported := Notice{Condition: protocol.WatchFinished, Key: "reported|live|1"}
	failed := Notice{Condition: protocol.WatchFinished, Key: "failed"}
	for _, c := range []struct {
		name string
		run  *domain.Run
		n    Notice
		want bool
	}{
		{"a need of the owner's run", own(nil), need, true},
		{"a need of someone else's run", own(func(r *domain.Run) { r.MemberID = "bob" }), need, false},
		{"a success parked for review", own(nil), reported, false},
		{"a success never put up for review", own(func(r *domain.Run) { r.Review = "" }), reported, false},
		{"a success put off for later", own(func(r *domain.Run) { r.Review = domain.ReviewLater }), reported, false},
		{"a failure nobody has seen", own(func(r *domain.Run) { r.OutcomeUnseen = true }), failed, false},
		{"a failure already seen", own(nil), failed, false},
		{"a subsession success", own(func(r *domain.Run) { r.ParentRunID = "run-parent" }), reported, false},
		{"a subsession failure", own(func(r *domain.Run) { r.OutcomeUnseen, r.ParentRunID = true, "run-parent" }), failed, false},
		{"closed as merged", own(nil), Notice{Condition: protocol.WatchFinished, Key: "merged"}, false},
		{"closed as abandoned", own(nil), Notice{Condition: protocol.WatchFinished, Key: "abandoned"}, false},
		{"stopped", own(nil), Notice{Condition: protocol.WatchFinished, Key: "interrupted"}, false},
		{"completed", own(nil), Notice{Condition: protocol.WatchFinished, Key: "completed"}, false},
		{"its pull request merged", own(nil), Notice{Condition: protocol.WatchPRMerged, Key: "merged"}, false},
		{"a need entered before the server started", own(func(r *domain.Run) { r.StatusChangedAt = &before }), need, false},
		{"a success parked before the server started", own(func(r *domain.Run) { r.StatusChangedAt = &before }), reported, false},
		{"a success back from its subsessions after the server started", own(func(r *domain.Run) {
			after := started.Add(time.Minute)
			r.StatusChangedAt, r.ReviewChangedAt, r.SubsessionsEndedAt = &before, &before, &after
		}), reported, false},
		{"a question asked before the server started", own(func(r *domain.Run) { r.StatusChangedAt = &before }),
			Notice{Condition: protocol.WatchNeedsYou, Key: "input:s|question|q1"}, true},
	} {
		if got := ownerPushed(w, c.run, c.n, started); got != c.want {
			t.Errorf("%s: skipped = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestRenewedAssistantWatchTakesTheStandingNeedAsSeen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.assistant = &conversation{}
	_ = h.svc.Close()
	h.start()
	run := h.run(h.bob, "Long task")
	w := h.follow(h.ada, run)
	h.clock.advance(DefaultExpiry + time.Hour)
	h.eventually("expiry", func() bool { return h.watchState(w.ID).State == protocol.WatchExpired })

	// The assistant answers a question the run asked while the watch was
	// expired: renewing the watch does not announce it.
	h.runs.ask(run.ID, "q1", "Which region?")
	if again := h.follow(h.ada, run); again.ID != w.ID || again.State != protocol.WatchActive {
		t.Fatalf("following an expired watch = %+v, want %s renewed", again, w.ID)
	}
	h.settle()
	if got := h.notices(w.ID); len(got) != 0 {
		t.Fatalf("notices after the renewal = %q, want none", bodies(got))
	}
	h.runs.ask(run.ID, "q2", "Deploy now?")
	h.publish(run.ID, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	h.eventually("the next question", func() bool { return len(h.notices(w.ID)) == 1 })
}

func TestPausedAssistantWatchHoldsItsConversationNotices(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	stalled := &conversation{stall: true}
	h.assistant = stalled
	_ = h.svc.Close()
	h.start()
	run := h.run(h.bob, "Rotate the keys")
	w := h.follow(h.ada, run)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: no credentials")
	h.eventually("the notice", func() bool { return len(h.notices(w.ID)) == 1 })

	// Paused while its notice was still to be written: the restart keeps it
	// pending until Ada resumes the watch.
	paused, resumed := true, false
	if _, err := h.svc.Update(h.ctx, h.ada.ID, protocol.WatchUpdateParams{WatchID: w.ID, Paused: &paused}); err != nil {
		t.Fatal(err)
	}
	_ = h.svc.Close()
	talk := &conversation{}
	h.assistant = talk
	h.start()
	h.clock.advance(time.Minute)
	h.settle()
	if got := talk.written(); len(got) != 0 {
		t.Fatalf("written while paused = %+v, want nothing", got)
	}
	if d := deliveryOf(h.notices(w.ID)[0], protocol.WatchChannelAssistant); d.Status != protocol.WatchStatusPending {
		t.Fatalf("assistant delivery while paused = %+v, want pending", d)
	}
	if _, err := h.svc.Update(h.ctx, h.ada.ID, protocol.WatchUpdateParams{WatchID: w.ID, Paused: &resumed}); err != nil {
		t.Fatal(err)
	}
	h.eventually("the delivery after resuming", func() bool { return len(talk.written()) == 1 })
}

func TestAssistantWatchOfARelaunchedRunStartsAgain(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.assistant = &conversation{}
	_ = h.svc.Close()
	h.start()
	run := h.run(h.bob, "Retry the import")
	first := h.follow(h.ada, run)
	h.status(run, domain.RunAbandoned, "", "closed")
	h.eventually("the watch to be done", func() bool { return h.watchState(first.ID).State == protocol.WatchDone })

	// Writing to a run that ended keeps its done watch.
	if again := h.follow(h.ada, run); again.ID != first.ID || again.State != protocol.WatchDone {
		t.Fatalf("following the ended run = %+v, want %s left done", again, first.ID)
	}

	// The run is relaunched and the assistant writes to it: a new watch
	// announces its next end, even the same one.
	h.status(run, domain.RunRunning, domain.ActivityWorking, "")
	second := h.follow(h.ada, run)
	if second.ID == first.ID || second.State != protocol.WatchActive {
		t.Fatalf("following the relaunched run = %+v, want a new active watch", second)
	}
	if again := h.follow(h.ada, run); again.ID != second.ID {
		t.Fatalf("following again made watch %s, want %s kept", again.ID, second.ID)
	}
	h.status(run, domain.RunAbandoned, "", "closed")
	h.eventually("the second end", func() bool { return len(h.notices(second.ID)) == 1 })
	if got := h.notices(first.ID); len(got) != 1 {
		t.Fatalf("first watch notices = %q, want its own end alone", bodies(got))
	}
}

func TestAssistantWatchAnnouncesAnEndReachedBeforeItBegan(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.assistant = &conversation{}
	_ = h.svc.Close()
	h.start()
	run := h.run(h.bob, "Fails at once")
	h.status(run, domain.RunFailed, "", "image not found")

	// The run the assistant just launched failed before its watch began:
	// that end is the news.
	w := h.follow(h.ada, run)
	h.eventually("the end in the conversation", func() bool { return len(h.assistant.(*conversation).written()) == 1 })
	if got := h.notices(w.ID); len(got) != 1 || got[0].Body != "Failed: image not found" {
		t.Fatalf("notices = %q, want the failure", bodies(got))
	}
	h.eventually("the watch to be done", func() bool { return h.watchState(w.ID).State == protocol.WatchDone })
	if _, err := h.svc.Create(h.ctx, h.ada.ID, protocol.WatchCreateParams{Target: runTarget(run)}); err == nil {
		t.Fatal("a dashboard watch on the ended run was created, want it refused")
	}
}

func TestAssistantNoticeWithoutItsToastIsDeliveredWithTheReason(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	talk := &conversation{toast: errors.New("event log full")}
	h.assistant = talk
	_ = h.svc.Close()
	h.start()
	run := h.run(h.bob, "Rotate the keys")
	w := h.follow(h.ada, run)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: no credentials")
	h.eventually("the assistant delivery", func() bool {
		n := h.notices(w.ID)
		return len(n) == 1 && deliveryOf(n[0], protocol.WatchChannelAssistant).Status != protocol.WatchStatusPending
	})
	d := deliveryOf(h.notices(w.ID)[0], protocol.WatchChannelAssistant)
	if d.Status != protocol.WatchStatusDelivered || d.Detail != "written to the conversation, but its toast was not raised: event log full" {
		t.Fatalf("assistant delivery = %+v, want delivered with the toast's error", d)
	}
	h.settle()
	if got := talk.written(); len(got) != 1 {
		t.Fatalf("written = %d notices, want the one, not retried", len(got))
	}
}

// A subsession's outcome is for its parent agent only: the assistant's own
// follow of the subsession never announces it, whatever the parent does,
// while a watch someone asked for on that subsession hears of it at once.
// TestAFollowLeavesAnotherClientsWatchUnderItsKeyAlone: a watch stored
// under the follow key by another client is neither returned nor renewed.
func TestAFollowLeavesAnotherClientsWatchUnderItsKeyAlone(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	run := h.run(h.ada, "Fix the login redirect")
	other, err := h.svc.create(h.ctx, h.ada.ID, protocol.WatchCreateParams{
		Target:         runTarget(run),
		Source:         protocol.WatchSourceDashboard,
		IdempotencyKey: followKeyPrefix + string(run.ID),
	}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	stored := h.watchState(other.Watch.ID)
	stored.State = protocol.WatchExpired
	if err := h.db.UpdateWatch(h.ctx, stored); err != nil {
		t.Fatal(err)
	}
	w := h.follow(h.ada, run)
	if w.ID == other.Watch.ID || w.Source != protocol.WatchSourceAssistant || w.State != protocol.WatchActive {
		t.Fatalf("follow = %+v, want a new active assistant watch", w)
	}
	if got := h.watchState(other.Watch.ID); got.Source != protocol.WatchSourceDashboard || got.State != protocol.WatchExpired {
		t.Fatalf("the other watch = %s %s, want it left dashboard and expired", got.Source, got.State)
	}
}

func TestAFollowNeverAnnouncesASubsessionOutcome(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.assistant = &conversation{}
	_ = h.svc.Close()
	h.start()
	parent := h.run(h.ada, "Lead the migration")
	h.status(parent, domain.RunNeedsAttention, domain.ActivityWaitingAgents, "waiting for 2 subsessions")
	child := func(task string) *domain.Run {
		t.Helper()
		reserved, _, err := h.db.ReserveChild(h.ctx, &domain.ChildReservation{
			ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: h.ws.ID,
			OwnerID: h.ada.ID, AccountID: h.ada.ID, Harness: "claude", Mode: domain.LaunchACP, Task: task,
			IdempotencyKey: task, RequestHash: task,
		})
		if err != nil {
			t.Fatal(err)
		}
		run := &domain.Run{ID: reserved.RunID, WorkspaceID: h.ws.ID, MemberID: h.ada.ID, Task: task, Harness: "claude",
			Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
		if err = h.db.CreateRunWithID(h.ctx, run); err != nil {
			t.Fatal(err)
		}
		return run
	}
	done, broke := child("Port the schema"), child("Port the triggers")
	requested := child("Port the indexes")
	auto := h.follow(h.ada, requested)
	res, err := h.svc.Create(h.ctx, h.ada.ID, protocol.WatchCreateParams{Target: runTarget(requested), Source: protocol.WatchSourceAssistant})
	if err != nil || res.Watch.ID != auto.ID {
		t.Fatalf("assistant request = %+v, %v; want follow %s", res.Watch, err, auto.ID)
	}
	if _, err := h.db.FinishRunReported(h.ctx, requested.ID, domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	h.publish(requested.ID, events.RunStatusPayload{To: domain.RunNeedsAttention, Activity: domain.ActivityFinished, OutcomeUnseen: true})
	asked := h.watch(h.ada, runTarget(done))
	followed := h.follow(h.ada, done)
	if followed.ID == asked.Watch.ID {
		t.Fatalf("the follow took over the asked-for watch %s", asked.Watch.ID)
	}
	failedFollow := h.follow(h.ada, broke)
	if _, err := h.db.FinishRunReported(h.ctx, done.ID, domain.RunNeedsAttention, "agent reported success", domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.db.SetRunReview(h.ctx, done.ID, domain.ReviewReady); err != nil {
		t.Fatal(err)
	}
	h.publish(done.ID, events.RunStatusPayload{To: domain.RunNeedsAttention, Activity: domain.ActivityFinished, OutcomeUnseen: true})
	if _, err := h.db.FinishRunReported(h.ctx, broke.ID, domain.RunFailed, "agent failed", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	h.publish(broke.ID, events.RunStatusPayload{From: domain.RunRunning, To: domain.RunFailed, OutcomeUnseen: true})
	h.eventually("the asked-for watch's finish", func() bool { return len(h.notices(asked.Watch.ID)) == 1 })
	h.settle()
	if got := h.notices(auto.ID); len(got) != 1 || got[0].Condition != protocol.WatchFinished {
		t.Fatalf("requested subsession notices = %q, want the finish", bodies(got))
	}
	if got := append(h.notices(followed.ID), h.notices(failedFollow.ID)...); len(got) != 0 {
		t.Fatalf("follow notices under a working parent = %q, want none", bodies(got))
	}
	h.status(parent, domain.RunNeedsAttention, domain.ActivityWaiting, "turn ended without a report")
	h.publish(done.ID, events.RunStatusPayload{To: domain.RunNeedsAttention, Activity: domain.ActivityFinished, OutcomeUnseen: true})
	h.settle()
	if got := append(h.notices(followed.ID), h.notices(failedFollow.ID)...); len(got) != 0 {
		t.Fatalf("follow notices once the parent stopped = %q, want none", bodies(got))
	}

	// Adopting the follow after a report must not announce it. A new
	// question and a later success on the same child are still news.
	late := child("Port the views")
	follow := h.follow(h.ada, late)
	if _, err := h.db.FinishRunReported(h.ctx, late.ID, domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	h.publish(late.ID, events.RunStatusPayload{To: domain.RunNeedsAttention, Activity: domain.ActivityFinished})
	h.settle()
	adopted := h.watch(h.ada, runTarget(late)).Watch
	if adopted.ID != follow.ID || !adopted.Adopted {
		t.Fatalf("watch = %+v, want follow %s adopted", adopted, follow.ID)
	}
	if got := h.notices(adopted.ID); len(got) != 0 {
		t.Fatalf("notices on adoption = %q, want no earlier finish", bodies(got))
	}
	h.status(late, domain.RunRunning, domain.ActivityWorking, "")
	h.runs.ask(late.ID, "q1", "Which schema?")
	h.publish(late.ID, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(late.ID)})
	h.settle()
	h.runs.answer(late.ID)
	if _, err := h.db.FinishRunReported(h.ctx, late.ID, domain.RunCompleted, domain.ReportedSuccessReason, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	h.publish(late.ID, events.RunStatusPayload{To: domain.RunCompleted})
	h.settle()
	if got := h.notices(adopted.ID); len(got) != 2 || got[0].Condition != protocol.WatchNeedsYou || got[1].Condition != protocol.WatchFinished {
		t.Fatalf("notices after adoption = %q, want the question and new finish", bodies(got))
	}
}

func (h *harness) useAssistant(member *domain.Member, on bool) {
	h.t.Helper()
	st, err := h.db.AssistantSettings(h.ctx, member.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	st.Off = !on
	if err = h.db.PutAssistantSettings(h.ctx, member.ID, st); err != nil {
		h.t.Fatal(err)
	}
}

// TestAssistantOffPausesItsWatches: while Ada has the assistant off, its
// watch records, writes and pushes nothing, though it still runs; what
// happened meanwhile counts as seen, so turning the assistant on delivers
// only what happens after.
func TestAssistantOffPausesItsWatches(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.notifyAll(h.ada)
	talk := &conversation{}
	h.assistant = talk
	_ = h.svc.Close()
	h.start()
	phone := h.subscribe(h.ada)
	run := h.run(h.bob, "Rotate the keys")
	w := h.follow(h.ada, run)

	h.useAssistant(h.ada, false)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: no credentials")
	h.eventually("the need evaluated", func() bool {
		stored, err := h.db.GetWatch(h.ctx, w.ID)
		return err == nil && stored.Fired[protocol.WatchNeedsYou] != ""
	})
	h.settle()
	if n, got, pushed := h.notices(w.ID), talk.written(), phone.received.Load(); len(n) != 0 || len(got) != 0 || pushed != 0 {
		t.Fatalf("while off: %d notices, %d written, %d pushed; want none", len(n), len(got), pushed)
	}
	if st := h.watchState(w.ID).State; st != protocol.WatchActive {
		t.Fatalf("watch while off = %s, want it still active", st)
	}

	h.useAssistant(h.ada, true)
	h.clock.advance(time.Minute)
	h.settle()
	if n := h.notices(w.ID); len(n) != 0 {
		t.Fatalf("notices after turning it on = %q, want nothing from while it was off", bodies(n))
	}
	h.runs.answer(run.ID)
	h.status(run, domain.RunAbandoned, "", "closed")
	h.eventually("the end in the conversation", func() bool { return len(talk.written()) == 1 })
	if got := talk.written()[0]; got.Condition != protocol.WatchFinished {
		t.Fatalf("written after turning it on = %+v, want the end only", got)
	}
}

// TestAssistantNoticePendingWhenTurnedOffIsSkipped: a notice still to be
// written when Ada turns the assistant off is never written, and says why.
func TestAssistantNoticePendingWhenTurnedOffIsSkipped(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.assistant = &conversation{stall: true}
	_ = h.svc.Close()
	h.start()
	run := h.run(h.bob, "Rotate the keys")
	w := h.follow(h.ada, run)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: no credentials")
	h.eventually("the notice", func() bool { return len(h.notices(w.ID)) == 1 })

	h.useAssistant(h.ada, false)
	_ = h.svc.Close()
	talk := &conversation{}
	h.assistant = talk
	h.start()
	h.eventually("the skipped delivery", func() bool {
		return deliveryOf(h.notices(w.ID)[0], protocol.WatchChannelAssistant).Status == protocol.WatchStatusSkipped
	})
	if d := deliveryOf(h.notices(w.ID)[0], protocol.WatchChannelAssistant); d.Detail != errAssistantOff.Error() {
		t.Fatalf("skipped delivery = %+v, want the reason", d)
	}
	if got := talk.written(); len(got) != 0 {
		t.Fatalf("written while off = %+v, want nothing", got)
	}
}

// TestAssistantOffDropsItsQueuedPush: a push of an assistant watch that
// quiet hours held for the digest is not sent once Ada turns the assistant
// off, and says why.
func TestAssistantOffDropsItsQueuedPush(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	h.quiet(h.ada)
	run := h.run(h.bob, "Rotate the keys")
	w := h.follow(h.ada, run)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: no credentials")
	h.eventually("the push held", func() bool { return h.pushStatus(w.ID) == protocol.WatchStatusHeldQuiet })
	h.queued(h.ada.ID, 1)

	h.useAssistant(h.ada, false)
	h.digest(h.ada.ID)
	if d := pushOf(h.notices(w.ID)[0]); d.Status != protocol.WatchStatusCleared || d.Detail != errAssistantOff.Error() {
		t.Fatalf("held push after turning the assistant off = %+v, want it dropped with the reason", d)
	}
	if n := phone.received.Load(); n != 0 {
		t.Fatalf("device received %d pushes, want none", n)
	}
}

// TestAssistantOffDropsItsPendingRelay: a relay of an assistant watch
// still to be written when Ada turns the assistant off is not written.
func TestAssistantOffDropsItsPendingRelay(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	build, integrate := h.run(h.ada, "Build"), h.run(h.ada, "Integrate")
	res, err := h.svc.Create(h.ctx, h.ada.ID, protocol.WatchCreateParams{Target: runTarget(build), Conditions: []string{protocol.WatchFinished},
		RelayTo: []string{string(integrate.ID)}, Source: protocol.WatchSourceAssistant})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	h.inbox.fail.Store(true)
	h.status(build, domain.RunFailed, "", "tests failed")
	h.eventually("a failed relay attempt", func() bool {
		notes := h.notices(res.Watch.ID)
		return len(notes) == 1 && strings.HasPrefix(relayOf(notes[0], integrate.ID).Detail, "Retry")
	})

	h.useAssistant(h.ada, false)
	h.inbox.fail.Store(false)
	h.clock.advance(time.Hour)
	h.eventually("the relay dropped", func() bool {
		return relayOf(h.notices(res.Watch.ID)[0], integrate.ID).Status == protocol.WatchStatusSkipped
	})
	if d := relayOf(h.notices(res.Watch.ID)[0], integrate.ID); d.Detail != "Not relayed: "+errAssistantOff.Error() {
		t.Fatalf("relay = %+v, want the reason", d)
	}
	if n := len(h.inbox.messages(integrate.ID)); n != 0 {
		t.Fatalf("%d messages written while the assistant is off, want none", n)
	}
}

// TestAssistantOffKeepsAdoptedWatchesNotifying: a watch Ada asked for
// herself, before or after the assistant asked for the same one, keeps
// recording and pushing its notices while she has the assistant off; only
// the conversation is skipped.
func TestAssistantOffKeepsAdoptedWatchesNotifying(t *testing.T) {
	t.Parallel()
	for _, order := range [][2]string{
		{protocol.WatchSourceDashboard, protocol.WatchSourceAssistant},
		{protocol.WatchSourceAssistant, protocol.WatchSourceDashboard},
		{protocol.WatchSourceAssistant, protocol.WatchSourceMCP},
	} {
		t.Run(order[0]+" then "+order[1], func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			h.notifyAll(h.ada)
			talk := &conversation{}
			h.assistant = talk
			_ = h.svc.Close()
			h.start()
			phone := h.subscribe(h.ada)
			run := h.run(h.bob, "Rotate the keys")
			conditions := []string{protocol.WatchNeedsYou}
			first, err := h.svc.Create(h.ctx, h.ada.ID, protocol.WatchCreateParams{Target: runTarget(run), Conditions: conditions, Source: order[0]})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			second, err := h.svc.Create(h.ctx, h.ada.ID, protocol.WatchCreateParams{Target: runTarget(run), Conditions: conditions, Source: order[1]})
			if err != nil || second.Watch.ID != first.Watch.ID || second.Watch.Source != protocol.WatchSourceAssistant {
				t.Fatalf("the second ask = %+v, %v; want the one assistant watch", second.Watch, err)
			}

			h.useAssistant(h.ada, false)
			h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: no credentials")
			h.eventually("the push", func() bool { return phone.received.Load() == 1 })
			if notes := h.notices(first.Watch.ID); len(notes) != 1 {
				t.Fatalf("%d notices, want the need", len(notes))
			}
			h.eventually("the conversation skipped", func() bool {
				return deliveryOf(h.notices(first.Watch.ID)[0], protocol.WatchChannelAssistant).Status == protocol.WatchStatusSkipped
			})
			if got := talk.written(); len(got) != 0 {
				t.Fatalf("written while off = %+v, want nothing", got)
			}
		})
	}
}
