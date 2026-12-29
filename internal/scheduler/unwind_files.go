package scheduler

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
)

// turnFiles records run's files as each turn starts, for an unwind to restore,
// nil for a session no unwind restores them in.
func (s *Scheduler) turnFiles(run *domain.Run, profile harness.Profile) func(context.Context) string {
	if !profile.Capabilities.Unwind || len(run.Extras) > 0 {
		return nil
	}
	return func(ctx context.Context) string {
		tree, err := s.cfg.Git.CheckoutTree(ctx, run.ID)
		if err != nil && ctx.Err() == nil {
			slog.Warn("scheduler: record the files of a turn", "run", run.ID, "error", err)
		}
		return tree
	}
}

// filesBack takes the files of a session along with its conversation. The zero
// value leaves them alone.
type filesBack struct {
	s   *Scheduler
	run domain.RunID
	// tree is the state to restore.
	tree string
	// from is the state the files are in.
	from string
}

// to checks that the files can go back to what they were at the start of the
// turn whose item from is.
func (f *filesBack) to(ctx context.Context, log *acphost.Log, from int64) error {
	if f.s == nil {
		return nil
	}
	tree, err := acphost.FilesAt(log, from)
	if err != nil {
		return err
	}
	if tree == "" {
		return &gitengine.RestoreRefused{Reason: "there is no record of the files from this message"}
	}
	f.tree = tree
	_, err = f.plan(ctx)
	return err
}

// plan records the files as they are now, checks that they can go back to
// f.tree and returns the restore that takes them there.
func (f *filesBack) plan(ctx context.Context) (*filesBack, error) {
	from, err := f.s.cfg.Git.CheckoutTree(ctx, f.run)
	if err != nil {
		return nil, fmt.Errorf("record the files: %w", err)
	}
	planned := *f
	planned.from, planned.tree, err = f.s.cfg.Git.PlanRestore(ctx, f.run, from, f.tree)
	return &planned, err
}

func (f *filesBack) restore(ctx context.Context) error {
	if f.s == nil {
		return nil
	}
	if err := f.s.cfg.Git.RestoreFiles(ctx, f.run, f.from, f.tree); err != nil {
		return fmt.Errorf("restore the files: %w", err)
	}
	return nil
}

// undo puts the files back as restore found them.
func (f *filesBack) undo(ctx context.Context) error {
	back := *f
	back.from, back.tree = f.tree, f.from
	return back.restore(ctx)
}
