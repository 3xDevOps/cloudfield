package scheduler

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
)

func TestACheckoutKeptForItsUnpublishedCommitsIsSaidOnceOnTheSession(t *testing.T) {
	clock, advance := movableClock()
	e := newTestEnv(t, func(cfg *Config) {
		cfg.RunContainerTTL = -time.Second
		cfg.CheckoutTTL = time.Hour
		cfg.Now = clock
	})
	e.sched.UseEvidence(newSchedulerEvidenceCapture(e.ws.ID))
	run, _ := e.launchFake(t, "unpublished commits")
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	row, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-2 * time.Hour)
	row.FinishedAt = &old
	if err = e.db.UpdateRun(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	kept := fmt.Errorf("gitengine: keep the checkout of session %s, %w: its VM reported HEAD %s, which was never copied to the server", run.ID, gitengine.ErrCheckoutKept, strings.Repeat("ab", 20))
	e.git.mu.Lock()
	e.git.removeErr = kept
	e.git.mu.Unlock()
	sweep := func() {
		e.sched.sweepCheckouts(t.Context(), time.Now().UTC().Add(-e.sched.cfg.CheckoutTTL))
	}

	sub := e.subscribe(t)
	sweep()
	if note := timelineNote(t, sub, run.ID, "keeps this session's checkout"); !strings.Contains(note, kept.Error()) {
		t.Fatalf("timeline note %q does not give the reason %q", note, kept.Error())
	}
	if _, statErr := os.Stat(row.Worktree); statErr != nil {
		t.Fatalf("checkout removed: %v", statErr)
	}

	again := e.subscribe(t)
	advance(cleanupRetryBase)
	sweep()
	e.sched.publishTimeline(t.Context(), e.ws.ID, run.ID, "", events.TimelineNote, "end of the second sweep")
	if note := timelineNote(t, again, run.ID, ""); note != "end of the second sweep" {
		t.Fatalf("a second failed cleanup noted %q, want no note", note)
	}
}
