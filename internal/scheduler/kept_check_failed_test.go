package scheduler

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
)

// refusingCheckGit is fakeGit whose check for work a commit cannot carry
// meets an object of the checkout the server refused.
type refusingCheckGit struct{ *fakeGit }

func (refusingCheckGit) CheckUncarried(_ context.Context, run domain.RunID) error {
	refused := fmt.Errorf("gitengine: %w: file .git/objects/ab/cd is cut short and git will not replace it: delete it in the session, resumed if it ended", gitengine.ErrObjectsRefused)
	return fmt.Errorf("gitengine: checkout reader of session %s: %w", run, fmt.Errorf("gitengine: read checkout objects/ab: %w", refused))
}

// A checkout kept because its check met a refused object gives the
// refusal's own sentence after why it is kept, with no step of the
// server's.
func TestACheckoutKeptForARefusedObjectSaysTheRefusal(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.Git = refusingCheckGit{cfg.Git.(*fakeGit)} })
	run, _ := e.launchFake(t, "a refused object")
	closeEnded(t, e, run)
	want := keptCheckFailed + ": the server refused an object of the checkout: file .git/objects/ab/cd is cut short"
	if rows := e.refusals(t, run.ID); len(rows) != 1 || !strings.HasPrefix(rows[0].Failure, want) || strings.Contains(rows[0].Failure, "gitengine:") {
		t.Fatalf("rows after the end = %+v; want the checkout kept, why starting %q", rows, want)
	}
}

// A container session whose check for work a commit cannot carry never
// finishes keeps its checkout with a checkout-kept row giving the check's
// error, which Discard deletes; once the check finishes, the hourly pass
// removes the checkout and the row.
func TestACheckoutKeptForAFailedCheckShowsAndDiscards(t *testing.T) {
	t.Parallel()
	var g *stuckCheckGit
	e := newTestEnv(t, func(cfg *Config) {
		cfg.captureAnswer = 50 * time.Millisecond
		cfg.uncarriedCheck = 200 * time.Millisecond
		g = newStuckCheckGit(cfg.Git.(*fakeGit))
		cfg.Git = g
	})
	ctx := t.Context()
	discarded, _ := e.launchFake(t, "a FIFO named .gitignore, discarded")
	passed, _ := e.launchFake(t, "a FIFO named .gitignore, then removed")
	for _, run := range []*domain.Run{discarded, passed} {
		g.setStuck(run.ID, true)
		row := closeEnded(t, e, run)
		if _, err := os.Stat(row.Worktree); err != nil {
			t.Fatalf("the checkout of %s went: %v", run.ID, err)
		}
		rows := e.refusals(t, run.ID)
		if len(rows) != 1 || rows[0].Outcome != domain.PublishCheckoutKept ||
			!strings.HasPrefix(rows[0].Failure, "Cloudfield could not check this checkout for work a commit cannot carry: ") || !strings.Contains(rows[0].Failure, "FIFO named .gitignore") {
			t.Fatalf("rows of %s after the end = %+v; want the checkout kept with the check's error", run.ID, rows)
		}
	}
	if err := e.sched.DiscardKept(ctx, discarded.ID, e.member.ID); err != nil {
		t.Fatalf("DiscardKept: %v", err)
	}
	if _, err := os.Stat(discarded.Worktree); !os.IsNotExist(err) || len(e.refusals(t, discarded.ID)) != 0 {
		t.Fatalf("after Discard: checkout %v, rows %+v; want both gone", err, e.refusals(t, discarded.ID))
	}
	g.setStuck(passed.ID, false)
	e.sched.sweepKept(t, ctx)
	if _, err := os.Stat(passed.Worktree); !os.IsNotExist(err) || len(e.refusals(t, passed.ID)) != 0 {
		t.Fatalf("after a pass whose check finished: checkout %v, rows %+v; want both gone", err, e.refusals(t, passed.ID))
	}
}
