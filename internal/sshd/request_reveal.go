package sshd

import (
	"context"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/shadow"
)

// revealRequest closes the pick of run's permission request as member's
// answer option. Only the session owner's own answer is the person's; an
// answer that also turned on Always allow is vouched for by it.
func (s *Server) revealRequest(ctx context.Context, member domain.MemberID, run domain.RunID, request, option string, always bool) error {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return fmt.Errorf("record the answer to request %s: %w", request, err)
	}
	c := shadow.Close{As: "answered", Answer: option, At: time.Now().UTC()}
	if member == r.MemberID {
		c.Actor = shadow.ActorPerson
	}
	if always {
		c.Voucher = "always:" + string(member)
	}
	if err := s.cfg.Store.RevealPick(context.WithoutCancel(ctx), r.MemberID, shadow.PermissionItem(run, request), c); err != nil {
		return fmt.Errorf("record the answer to request %s: %w", request, err)
	}
	return nil
}
