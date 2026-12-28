package workerrecovery

import (
	"context"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// ApplyFiles materializes tree on the fresh primary at head, preserving
// HEAD and the index. It must target the same guest as the Git client.
type ApplyFiles func(ctx context.Context, key domain.RunID, head, tree string) error

func (c *Controller) freshCheckout(ctx context.Context, dst Target, engine *gitengine.Engine, g *guest.Git) (*domain.Run, error) {
	if engine == nil || g == nil {
		return nil, errors.New("workerrecovery: missing checkout recovery binding")
	}
	run, err := c.target(ctx, dst)
	if err != nil {
		return nil, err
	}
	parks, err := c.db.SelectedParks(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	if len(parks) != 0 {
		return nil, errors.New("workerrecovery: cannot replay git work over a parked checkout")
	}
	return run, nil
}

// PrepareGit sends the staged commit to the fresh disk before the first
// guest Setup. Set the recorded checkout's Head to the returned ID.
func (c *Controller) PrepareGit(ctx context.Context, dst Target, engine *gitengine.Engine, g *guest.Git) (string, error) {
	run, err := c.freshCheckout(ctx, dst, engine, g)
	if err != nil {
		return "", err
	}
	head, err := engine.PrepareWorkerGit(ctx, run, g)
	if err != nil {
		return "", err
	}
	if _, err = c.target(ctx, dst); err != nil {
		return "", err
	}
	return head, nil
}

// RestoreGit runs after Setup on a fresh checkout, never over a park.
// The caller supplies the team's engine and a generation-bound guest.
func (c *Controller) RestoreGit(ctx context.Context, dst Target, engine *gitengine.Engine, g *guest.Git, apply ApplyFiles) error {
	if apply == nil {
		return errors.New("workerrecovery: missing working file installer")
	}
	run, err := c.freshCheckout(ctx, dst, engine, g)
	if err != nil {
		return err
	}
	if err = engine.RestoreWorkerGit(ctx, run, g, apply); err != nil {
		return err
	}
	_, err = c.target(ctx, dst)
	return err
}
