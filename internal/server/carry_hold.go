package server

import (
	"context"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/push"
)

// carryHolds is a carry.Holder as the push path's Holds.
type carryHolds struct{ *carry.Holder }

func (c carryHolds) Hold(ctx context.Context, member domain.MemberID, run *domain.Run, need push.HeldNeed) (time.Time, error) {
	return c.Holder.Hold(ctx, member, run, carry.HoldNeed{Key: need.Key, Question: need.Question, Request: need.Request, Since: need.Since})
}

// pushHolds is holder as the push path's Holds: nil unless holder is
// wired, so a server that holds no push reads and writes no hold.
func pushHolds(holder *carry.Holder) push.Holds {
	if !holder.Wired() {
		return nil
	}
	return carryHolds{holder}
}

// releaseOnCarryChange is the sshd hook that releases a member's held
// pushes in a tree carry.set left no longer carried: nil unless holder is
// wired.
func releaseOnCarryChange(holder *carry.Holder) func(context.Context, domain.MemberID, domain.RunID) error {
	if !holder.Wired() {
		return nil
	}
	return func(ctx context.Context, member domain.MemberID, root domain.RunID) error {
		return holder.ReleaseHeldTree(ctx, member, root, carry.ReleaseCarryChanged)
	}
}

// releaseHoldsAtStart has a wired holder's releases read their runs again
// in svc, and releases every hold a former start left: a restart ends
// every wake.
func releaseHoldsAtStart(ctx context.Context, holder *carry.Holder, svc *push.Service) error {
	if !holder.Wired() {
		return nil
	}
	holder.Recheck = svc.Recheck
	return holder.ReleaseHeld(ctx, carry.Need{}, carry.ReleaseRestart, "")
}
