package teamlimit

import (
	"context"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// ProtectionSource checks the VM identity, owner hold and pending questions
// in one controller snapshot. A missing, changed or released VM is an error.
type ProtectionSource interface {
	RunPauseProtection(context.Context, domain.RunID, string, int64) (bool, error)
}

// KeepPaused checks one VM against the owning team's controller. The answer
// applies only to this check. Repeat it under the action lock before stopping.
func KeepPaused(ctx context.Context, source ProtectionSource, id domain.RunID, machine string, generation int64) (bool, error) {
	if id == "" || machine == "" || generation <= 0 {
		return true, fmt.Errorf("%w: incomplete VM identity", ErrPending)
	}
	keep, err := source.RunPauseProtection(ctx, id, machine, generation)
	if err != nil {
		return true, fmt.Errorf("%w: read session pause protection: %w", ErrPending, err)
	}
	if err := ctx.Err(); err != nil {
		return true, fmt.Errorf("%w: %w", ErrPending, err)
	}
	return keep, nil
}
