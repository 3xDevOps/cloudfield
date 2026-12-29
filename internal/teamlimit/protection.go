package teamlimit

import (
	"context"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// ProtectionSource reads the owning controller's current session and questions.
type ProtectionSource interface {
	GetRun(context.Context, domain.RunID) (*domain.Run, error)
	RunQuestions(context.Context, []domain.RunID, time.Time) ([]*store.Question, error)
}

// KeepPaused checks one VM against the owning team's controller. The answer
// applies only to this check. Repeat it under the action lock before stopping.
func KeepPaused(ctx context.Context, source ProtectionSource, id domain.RunID, machine string, generation int64) (bool, error) {
	if id == "" || machine == "" || generation <= 0 {
		return true, fmt.Errorf("%w: incomplete VM identity", ErrPending)
	}
	questions, err := source.RunQuestions(ctx, []domain.RunID{id}, time.Now())
	if err != nil {
		return true, fmt.Errorf("%w: read session questions: %w", ErrPending, err)
	}
	for _, q := range questions {
		if q == nil || q.RunID != id || q.State != protocol.QuestionDefaulted {
			return true, nil
		}
	}
	r, err := source.GetRun(ctx, id)
	if err != nil {
		return true, fmt.Errorf("%w: read session: %w", ErrPending, err)
	}
	if err := ctx.Err(); err != nil {
		return true, fmt.Errorf("%w: %w", ErrPending, err)
	}
	if r == nil || r.ID != id || r.Machine != machine || r.VMGeneration != generation || r.SandboxReleasedAt != nil {
		return true, fmt.Errorf("%w: session VM changed", ErrPending)
	}
	return r.UnansweredQuestions != 0 || r.HeldForOwnerAt != nil, nil
}
