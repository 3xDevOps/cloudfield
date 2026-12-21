package workerrecovery

import (
	"context"
	"errors"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

// ApplyFiles materializes tree on the fresh primary at head, preserving
// HEAD and the index. It must target the same guest as the Git client.
type ApplyFiles func(ctx context.Context, key domain.RunID, head, tree string) error

// RestoreGit runs after Setup on a fresh checkout, never over a park.
// The caller supplies the team's engine and a generation-bound guest.
func (c *Controller) RestoreGit(ctx context.Context, dst Target, engine *gitengine.Engine, g *guest.Git, apply ApplyFiles) error {
	if engine == nil || g == nil || apply == nil {
		return errors.New("workerrecovery: missing checkout recovery binding")
	}
	run, err := c.target(ctx, dst)
	if err != nil {
		return err
	}
	parks, err := c.db.SelectedParks(ctx, run.ID)
	if err != nil {
		return err
	}
	if len(parks) != 0 {
		return errors.New("workerrecovery: cannot replay git work over a parked checkout")
	}
	if err = engine.RestoreWorkerGit(ctx, run, g, apply); err != nil {
		return err
	}
	_, err = c.target(ctx, dst)
	return err
}
