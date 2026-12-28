package carry

import (
	"context"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Marks reports whether a run's session tree is carried (state carried or
// ask_first).
type Marks interface {
	Marked(ctx context.Context, run domain.RunID) (bool, error)
}

// NoMarks marks no run.
type NoMarks struct{}

func (NoMarks) Marked(context.Context, domain.RunID) (bool, error) { return false, nil }

// RefusalSink receives each refusal after its carry_refusals row is written.
type RefusalSink interface {
	Refused(ctx context.Context, r Refusal) error
}
