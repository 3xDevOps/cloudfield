package class

import (
	"context"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// CarryFacts are a session's carried state as the class decision needs it.
type CarryFacts struct {
	// Carried: the Assistant may act alone on this session tree, not asked
	// to ask first, not taken over, and its mode is not off.
	Carried bool
	// Confined: its sandbox started confined. Carried && !Confined is the
	// fallback, where only the session's own default passes alone.
	Confined bool
}

// Carry reads a session's carried state. A state that cannot be read is
// not carried.
type Carry interface {
	CarryOf(ctx context.Context, run domain.RunID) (CarryFacts, error)
}
