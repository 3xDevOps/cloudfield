package server

import (
	"context"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/push"
)

// carryHolds is a carry.Holder as the push path's Holds.
type carryHolds struct{ *carry.Holder }

func (c carryHolds) Hold(ctx context.Context, member domain.MemberID, run *domain.Run, need push.HeldNeed) (time.Time, error) {
	return c.Holder.Hold(ctx, member, run, carry.HoldNeed{Key: need.Key, Question: need.Question, Request: need.Request, Since: need.Since})
}

// releaseHoldsAtStart has holder's releases read their runs again in svc,
// and releases every hold a former start left: a restart ends every wake.
func releaseHoldsAtStart(ctx context.Context, holder *carry.Holder, svc *push.Service) error {
	holder.Recheck = svc.Recheck
	return holder.ReleaseHeld(ctx, carry.Need{}, carry.ReleaseRestart, "")
}
