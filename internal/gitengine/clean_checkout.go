package gitengine

import (
	"context"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func (e *Engine) CleanCheckoutAt(ctx context.Context, run domain.RunID, commit string) (bool, error) {
	if !e.HostCheckout(run) {
		return false, nil
	}
	checkout, err := e.existingCheckoutPath(run)
	if err != nil {
		return false, err
	}
	head, err := e.checkoutHead(ctx, run, checkout)
	if err != nil || head != commit {
		return false, err
	}
	for _, args := range [][]string{
		{"diff-index", "--cached", "--name-only", head, "--"},
		{"diff-files", "--name-only", "--"},
		{"ls-files", "--others", "--exclude-standard", "--"},
	} {
		out, truncated, err := e.gitCheckoutBounded(ctx, run, checkout, 1, args...)
		if err != nil || truncated || out != "" {
			return false, err
		}
	}
	return true, nil
}
