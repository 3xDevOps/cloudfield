package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type releaseVerifier interface {
	VerifyReleaseWork(context.Context, *domain.Run) error
}

// needsPark asks for a park of a session's checkouts at generation, and
// at wake when a rescue VM read them.
type needsPark struct {
	error
	generation int64
	wake       uint64
	unreadable []domain.RunID
}

// request is the park need asks for, made at at.
func (need *needsPark) request(at time.Time) *parkRequest {
	return &parkRequest{
		Generation: need.generation, Wake: need.wake, At: at.UTC(),
		Unreadable: need.unreadable,
		Reason:     publicRunStatusReason(gitengine.ReasonText(need.error)),
	}
}

type releaseWork struct {
	git    releaseVerifier
	parks  checkoutParks
	db     store.Store
	budget time.Duration
}

func (p releaseWork) Prove(ctx context.Context, id domain.RunID, sandbox runtime.ID) error {
	if sandbox == "" {
		return errors.New("no sandbox to verify")
	}
	ctx, cancel := context.WithTimeout(ctx, p.budget)
	defer cancel()
	run, err := p.db.GetRun(ctx, id)
	if err != nil {
		return err
	}
	if elsewhere(run) {
		return errors.New("waiting for the worker's release receipts")
	}
	if err = p.git.VerifyReleaseWork(ctx, run); err != nil {
		// A flatten refused after the VM stopped would hold the release
		// for ever: such a proof is taken back as any other.
		check, ok := p.git.(parkPreflight)
		if !ok || p.parks == nil {
			return fmt.Errorf("%w; this server cannot keep the checkouts as images", err)
		}
		for _, key := range checkoutKeys(run) {
			if parkErr := check.CanFlattenVMCheckout(key); parkErr != nil {
				return fmt.Errorf("%w; the checkouts cannot be kept as images: %w", err, parkErr)
			}
		}
		return &needsPark{error: err, generation: run.VMGeneration}
	}
	if p.parks == nil {
		return nil
	}
	// The carry holds what every earlier readable image of these checkouts held.
	return p.parks.SupersedeParks(ctx, id, checkoutKeys(run))
}

type parkPreflight interface {
	CanFlattenVMCheckout(domain.RunID) error
}
