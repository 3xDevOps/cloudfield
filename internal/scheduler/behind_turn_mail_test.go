package scheduler

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Mail a turn holds back waits as a queued prompt does: a subsession's
// report behind a turn that shows no progress needs a member, and the
// reason says what waits.
func TestMailBehindAQuietEnhancedTurnNeedsYou(t *testing.T) {
	t.Parallel()
	e, run, _, ahead := quietEnhancedTurn(t)
	arrived := time.Now().UTC().Add(-time.Hour)
	for i, key := range []string{"behind-turn-1", "behind-turn-2"} {
		if err := e.db.AppendRunMessage(t.Context(), &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: run.ID, ToRun: run.ID,
			Body: "notice", IdempotencyKey: key, CreatedAt: arrived.Add(time.Duration(i) * time.Minute)}, 100); err != nil {
			t.Fatal(err)
		}
	}
	if r := refreshed(t, e, e.sched, run.ID); r.NeedsAttention(false) {
		t.Fatalf("mail behind a turn quiet for a moment: %s %q, want no need yet", r.Activity, r.Reason)
	}
	ahead.Store(int64(31 * time.Minute))
	stalled := refreshed(t, e, e.sched, run.ID)
	want := domain.BehindTurnReasonPrefix + "2 unread mail items (the oldest: a Cloudfield notice) have waited since " + arrived.Format("2006-01-02 15:04 UTC") +
		" behind a turn that shows no progress. Interrupt the turn, or wait for it."
	if stalled.Activity != domain.ActivityNeedsYou || stalled.Reason != want || e.sched.Stalled(run.ID, stalled.Activity) != domain.StallMessageBehindTurn {
		t.Fatalf("thirty-one minutes on: %s %q stalled %q, want needs-you %q", stalled.Activity, stalled.Reason, e.sched.Stalled(run.ID, stalled.Activity), want)
	}
}

// Mail an inbox read returned is not behind the turn: the reason counts only
// mail no read has returned, the same mail its time comes from.
func TestMailAnInboxReadReturnedIsNotCountedBehindATurn(t *testing.T) {
	t.Parallel()
	e, run, _, ahead := quietEnhancedTurn(t)
	read := time.Now().UTC().Add(-2 * time.Hour)
	if err := e.db.AppendRunMessage(t.Context(), &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: run.ID, ToRun: run.ID,
		Body: "notice", IdempotencyKey: "read-1", CreatedAt: read}, 100); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := e.db.DeliverRunMessages(t.Context(), run.ID, "", 10); err != nil {
		t.Fatal(err)
	}
	arrived := time.Now().UTC().Add(-time.Hour)
	if err := e.db.AppendRunMessage(t.Context(), &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: run.ID, ToRun: run.ID,
		Body: "notice", IdempotencyKey: "unread-1", CreatedAt: arrived}, 100); err != nil {
		t.Fatal(err)
	}
	ahead.Store(int64(31 * time.Minute))
	stalled := refreshed(t, e, e.sched, run.ID)
	want := domain.BehindTurnReasonPrefix + "a Cloudfield notice has waited since " + arrived.Format("2006-01-02 15:04 UTC") +
		" behind a turn that shows no progress. Interrupt the turn, or wait for it."
	if stalled.Activity != domain.ActivityNeedsYou || stalled.Reason != want {
		t.Fatalf("got %s %q, want needs-you %q", stalled.Activity, stalled.Reason, want)
	}
}
