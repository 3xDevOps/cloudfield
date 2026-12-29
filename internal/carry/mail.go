package carry

import (
	"context"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// RefuseMail refuses mail by method from run to the session to when run's
// sandbox started confined and to's did not, a takeover since included,
// and returns the line run reads; "" lets it pass.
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
	target, err := s.Confined(ctx, to)
	if err != nil {
		return "", fmt.Errorf("%s: %w", method, err)
	}
	if target {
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

// RefuseMemory refuses a write by method to team memory or team knowledge
// from run when what run writes is a carried session's (store
// WroteCarried), confined or in fallback: sessions that are not carried
// read both. It returns the line run reads; "" lets it pass. The refusal
// is recorded.
func (s *Service) RefuseMemory(ctx context.Context, run domain.RunID, method string) (string, error) {
	owner, err := s.store.WroteCarried(ctx, run)
	if err != nil {
		return "", fmt.Errorf("%s: %w", method, err)
	}
	if owner == "" {
		return "", nil
	}
	refused := method + ": a carried session writes no team memory; ask the person with cloudfield-internal ask"
	r, err := s.sessions.Run(ctx, run)
	if err != nil {
		return "", fmt.Errorf("%s: read session %s: %w", method, run, err)
	}
	if _, err := s.Refuse(ctx, Refusal{RunID: run, WorkspaceID: r.WorkspaceID, Kind: RefuseMemory, Ref: method, Message: refused}); err != nil {
		return "", fmt.Errorf("%s: %w", method, err)
	}
	return refused, nil
}
