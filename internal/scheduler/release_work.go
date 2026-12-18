package scheduler

import (
	"context"
	"errors"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type releaseVerifier interface {
	VerifyReleaseWork(context.Context, *domain.Run) error
}

type releaseWork struct {
	git    releaseVerifier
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
	return p.git.VerifyReleaseWork(ctx, run)
}
