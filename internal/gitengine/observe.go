package gitengine

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// CheckoutObservation is what one read of a checkout found: the commit
// HEAD names, and whether the checkout's files are exactly that commit's.
type CheckoutObservation struct {
	Head  string
	Clean bool
}

// ErrObserveExtraRepos refuses to observe a session with extra
// repositories, whose state one commit cannot name.
var ErrObserveExtraRepos = errors.New("gitengine: the session has extra repositories")

// ObserveRun reads run's checkout now, on the host or through its VM's
// guest. Every failure is an error, never a guess: a session with extra
// repositories, a guest older than the read, a VM that is not running, a
// HEAD that moved during the read, or ctx ending.
func (e *Engine) ObserveRun(ctx context.Context, run domain.RunID) (CheckoutObservation, error) {
	extras, err := e.extraKeys(run, false)
	if err != nil {
		return CheckoutObservation{}, err
	}
	if len(extras) > 0 {
		return CheckoutObservation{}, ErrObserveExtraRepos
	}
	meta, err := e.readRunMeta(run)
	if err != nil {
		return CheckoutObservation{}, err
	}
	if !meta.VM {
		return e.ObserveCheckout(ctx, run)
	}
	g, err := e.vmGit(ctx, run)
	if err != nil {
		return CheckoutObservation{}, err
	}
	head, clean, err := g.Observe(ctx, string(run))
	if err != nil {
		return CheckoutObservation{}, vmErr(err)
	}
	if !validObjectID(head) {
		return CheckoutObservation{}, fmt.Errorf("gitengine: observe %s: the guest named no commit", run)
	}
	return CheckoutObservation{Head: head, Clean: clean}, nil
}

// ObserveCheckout reads key's checkout on this machine's disk: HEAD, then
// whether git status over HEAD's tree, with the checkout's ignore rules,
// lists anything, then HEAD again, which must not have moved.
func (e *Engine) ObserveCheckout(ctx context.Context, key domain.RunID) (CheckoutObservation, error) {
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return CheckoutObservation{}, err
	}
	head, err := e.checkoutHead(ctx, key, checkout)
	if err != nil {
		return CheckoutObservation{}, err
	}
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return CheckoutObservation{}, err
	}
	dirty, err := e.worktreeDirty(ctx, key, checkout, store, "", head)
	if err != nil {
		return CheckoutObservation{}, err
	}
	again, err := e.checkoutHead(ctx, key, checkout)
	if err != nil {
		return CheckoutObservation{}, err
	}
	if again != head {
		return CheckoutObservation{}, fmt.Errorf("gitengine: observe %s: HEAD moved from %s to %s", key, head, again)
	}
	return CheckoutObservation{Head: head, Clean: !dirty}, nil
}
