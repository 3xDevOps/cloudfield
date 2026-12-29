package sshd

import (
	"context"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// markRecommends sets, on each open question in items, the option the
// member's own Assistant last recommended at the question's version. A
// recommendation is its writer's: only that member's own apps and
// Assistant read it, never a connector, and it shows only while the
// question stays at the version it named. Nothing is marked while the
// server does not take screens.
func (s *Server) markRecommends(ctx context.Context, member domain.MemberID, items []protocol.AttentionItem) error {
	if !s.cfg.AssistantScreens {
		return nil
	}
	if id, _ := ctx.Value(connIdentityKey{}).(connIdentity); id.connector != "" {
		return nil
	}
	var ids []string
	for _, it := range items {
		if it.Question != nil && it.Question.State == protocol.QuestionOpen {
			ids = append(ids, it.Question.ID)
		}
	}
	got, err := s.cfg.Store.Recommendations(ctx, member, ids)
	if err != nil || len(got) == 0 {
		return err
	}
	for _, it := range items {
		q := it.Question
		if q == nil || q.State != protocol.QuestionOpen {
			continue
		}
		for _, r := range got {
			if r.QuestionID == q.ID && r.Version == q.Version {
				q.Recommends = r.Option
				break
			}
		}
	}
	return nil
}
