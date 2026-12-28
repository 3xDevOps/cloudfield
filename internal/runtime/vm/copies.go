package vm

import (
	"context"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// copyTimeout bounds a call on working copies, which walks every file of
// the checkout or of each copy. It ends before the agent's command gives
// up (coordtransport, 2m3s), so the agent reads this server's answer.
const copyTimeout = 110 * time.Second

var _ runtime.CopyRuntime = (*Runtime)(nil)

// copyGit is the git service of id's VM, whose primary checkout has the
// VM's key.
func (r *Runtime) copyGit(ctx context.Context, id runtime.ID) (*guest.Git, string, error) {
	key, ok := vmKey(id)
	if !ok {
		return nil, "", fmt.Errorf("vm runtime: %s is not a VM", id)
	}
	g, err := r.Git(ctx, domain.RunID(key))
	return g, key, err
}

func (r *Runtime) CanCopy(ctx context.Context, id runtime.ID) (bool, error) {
	g, key, err := r.copyGit(ctx, id)
	if err != nil {
		return false, err
	}
	clones, _, err := g.ListCopies(ctx, key, true)
	return clones, err
}

func (r *Runtime) AddCopy(ctx context.Context, id runtime.ID, name, branch string) (guest.Copy, error) {
	g, key, err := r.copyGit(ctx, id)
	if err != nil {
		return guest.Copy{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, copyTimeout)
	defer cancel()
	return g.AddCopy(ctx, key, name, branch)
}

func (r *Runtime) ListCopies(ctx context.Context, id runtime.ID) ([]guest.Copy, error) {
	g, key, err := r.copyGit(ctx, id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, copyTimeout)
	defer cancel()
	_, copies, err := g.ListCopies(ctx, key, false)
	return copies, err
}

func (r *Runtime) RemoveCopy(ctx context.Context, id runtime.ID, name string, discard bool) ([]guest.KeptBranch, error) {
	g, key, err := r.copyGit(ctx, id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, copyTimeout)
	defer cancel()
	return g.RemoveCopy(ctx, key, name, discard)
}
