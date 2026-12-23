package children

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// ReviewedReturn is one open subsession of Parent resting on success
// Report from before the server returned subsessions: the commits its
// checkouts are proven at, or in Skip why it cannot be returned.
type ReviewedReturn struct {
	Run    domain.RunID           `json:"run_id"`
	Parent domain.RunID           `json:"parent_run_id"`
	Report string                 `json:"report_id"`
	Saved  []domain.SavedCheckout `json:"saved,omitempty"`
	Skip   string                 `json:"skip,omitempty"`
}

// ReturnPlan lists every such subsession and changes nothing.
func (s *Service) ReturnPlan(ctx context.Context) ([]ReviewedReturn, error) {
	list, err := s.cfg.Store.UnreturnedSuccesses(ctx)
	if err != nil {
		return nil, err
	}
	plan := make([]ReviewedReturn, 0, len(list))
	for _, u := range list {
		item := ReviewedReturn{Run: u.Run, Parent: u.Parent, Report: u.Report}
		if err = s.stillReturnable(ctx, u.Run)(nil); err == nil && s.controlled(u.Run) {
			err = domain.ErrReturnLater
		}
		if err == nil {
			item.Saved, err = s.cfg.Runs.ReturnReport(ctx, u.Run, u.Parent, u.Report)
		}
		if err != nil {
			item.Skip = err.Error()
		}
		plan = append(plan, item)
	}
	return plan, ctx.Err()
}

// ReturnReviewed returns each subsession of plan that is still as the plan
// read it: the same parent and report, with every checkout proven at the
// same commit as its end is written. Any other is skipped and stays as it
// is. audit records each one returned, before the next begins.
func (s *Service) ReturnReviewed(ctx context.Context, plan []ReviewedReturn, audit func(ReviewedReturn) error) ([]ReviewedReturn, error) {
	list, err := s.cfg.Store.UnreturnedSuccesses(ctx)
	if err != nil {
		return nil, err
	}
	done := make([]ReviewedReturn, 0, len(plan))
	for _, item := range plan {
		switch {
		case item.Skip != "" || len(item.Saved) == 0:
			item.Skip = "the plan does not prove its work saved"
		case !slices.Contains(list, store.UnreturnedSuccess{Run: item.Run, Parent: item.Parent, Report: item.Report}):
			item.Skip = "it no longer rests on that report under that parent"
		default:
			still := s.stillReturnable(ctx, item.Run)
			err = s.cfg.Runs.ReturnToParent(ctx, item.Run, item.Parent, item.Report, true, func(saved []domain.SavedCheckout) error {
				if !reflect.DeepEqual(saved, item.Saved) {
					return errors.New("its commits or the files git ignores in it changed since the plan")
				}
				return still(saved)
			})
			if err != nil {
				item.Skip = err.Error()
				break
			}
			s.publish(ctx, item.Parent, "")
			if err = audit(item); err != nil {
				return append(done, item), fmt.Errorf("record the return of subsession %s: %w", item.Run, err)
			}
		}
		done = append(done, item)
	}
	return done, ctx.Err()
}
