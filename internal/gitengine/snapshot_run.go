package gitengine

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

// errVMCheckout is a checkout inside a session VM, which the server cannot
// read at call time.
var errVMCheckout = errors.New("the checkout is inside the session's VM")

// SnapshotRun reads the changed paths of run's own checkout and each extra
// one now, never from an earlier snapshot. It publishes nothing. Any
// checkout it cannot read fails the whole read.
func (e *Engine) SnapshotRun(ctx context.Context, run *domain.Run) ([]events.RunDiffPayload, error) {
	ctx, cancel := context.WithTimeout(ctx, snapshotTimeout)
	defer cancel()
	keys := []domain.RunID{run.ID}
	extras, err := e.extraKeys(run.ID, false)
	if err != nil {
		return nil, fmt.Errorf("gitengine: list the session's checkouts: %w", err)
	}
	keys = append(keys, extras...)
	if len(keys) != 1+len(run.Extras) {
		return nil, fmt.Errorf("gitengine: session %s has %d checkouts, not %d", run.ID, len(keys), 1+len(run.Extras))
	}
	out := make([]events.RunDiffPayload, 0, len(keys))
	for _, key := range keys {
		p, err := e.snapshotCheckout(ctx, key)
		if err != nil {
			return nil, fmt.Errorf("gitengine: read the changed files of %s: %w", key, err)
		}
		out = append(out, p)
	}
	return out, nil
}

func (e *Engine) snapshotCheckout(ctx context.Context, key domain.RunID) (events.RunDiffPayload, error) {
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return events.RunDiffPayload{}, err
	}
	meta, err := e.readRunMeta(key)
	if err != nil {
		return events.RunDiffPayload{}, err
	}
	if meta.VM || e.cfg.Relay != nil {
		return events.RunDiffPayload{}, errVMCheckout
	}
	head, err := e.checkoutHead(ctx, key, checkout)
	if err != nil {
		return events.RunDiffPayload{}, err
	}
	base, err := e.effectiveBase(ctx, key, checkout, head, meta.Base, meta.BaseBranch)
	if err != nil {
		return events.RunDiffPayload{}, err
	}
	files, truncated, err := e.diffStats(ctx, key, checkout, base)
	if err != nil {
		return events.RunDiffPayload{}, err
	}
	return events.RunDiffPayload{Files: files, Truncated: truncated, Base: base, Head: head}, nil
}
