package scheduler

import (
	"context"
	"errors"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type releaseVerifier interface {
	VerifyReleaseWork(context.Context, *domain.Run) error
}

type needsPark struct {
	error
	generation int64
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
	var before map[domain.RunID]artifact.Park
	if p.parks != nil {
		before, err = p.parks.SelectedParks(ctx, id)
		if err != nil {
			return err
		}
	}
	if err = p.git.VerifyReleaseWork(ctx, run); err != nil {
		return &needsPark{error: err, generation: run.VMGeneration}
	}
	// A later carry supersedes only the readable images it replaced.
	for _, key := range checkoutKeys(run) {
		if park, ok := before[key]; ok && park.Readable {
			if err = p.parks.ForgetPark(ctx, id, key, park.Manifest); err != nil {
				return err
			}
		}
	}
	return nil
}
