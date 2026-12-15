package carry

import (
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// RefuseMail refuses mail by method from run to the session to when run's
// sandbox started confined, a takeover since included, and to is not
// confined, and returns the line run reads; "" lets it pass.
// An empty to is the person, whom a confined session may always ask. The
// refusal is recorded.
func (s *Service) RefuseMail(ctx context.Context, run, to domain.RunID, method string) (string, error) {
	if to == "" || to == run {
		return "", nil
	}
	confined, err := s.Confined(ctx, run)
	if err != nil {
		return "", fmt.Errorf("%s: %w", method, err)
	}
	if !confined {
		return "", nil
	}
	target, _, err := s.mode(ctx, to)
	if err != nil {
		return "", fmt.Errorf("%s: read the carry mode of %s: %w", method, to, err)
	}
	if target == ModeConfined {
		return "", nil
	}
	refused := method + ": a carried session messages only carried sessions; ask the person with cloudfield-internal ask"
	r, err := s.sessions.Run(ctx, run)
	if err != nil {
		return "", fmt.Errorf("%s: read session %s: %w", method, run, err)
	}
	if _, err := s.Refuse(ctx, Refusal{RunID: run, WorkspaceID: r.WorkspaceID, Kind: RefuseMail, Ref: string(to), Message: refused}); err != nil {
		return "", fmt.Errorf("%s: %w", method, err)
	}
	return refused, nil
}
