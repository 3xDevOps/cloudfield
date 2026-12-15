package carry

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// treeState is what the owner's mark on a run's tree and its sandbox make
// of the run.
type treeState struct {
	Carried, AskFirst, TakenOver bool
	Mode                         Mode
	Reason                       reason.Reason
	Liftable, Lifted             bool
}

// treeStateOf reads run's tree row for run's owner, then its mode. A run
// handed to its owner, or using another member's home, is carried for
// nobody. Any read error is Mode off with the error.
func (s *Service) treeStateOf(ctx context.Context, run *domain.Run) (treeState, error) {
	off := treeState{Mode: ModeOff}
	if run.AdoptionNeeded || (run.HomeMemberID != "" && run.HomeMemberID != run.MemberID) {
		return off, nil
	}
	row, err := s.store.CarriedTreeOf(ctx, run.MemberID, run.ID)
	if errors.Is(err, store.ErrNotFound) {
		return off, nil
	}
	if err != nil {
		return off, fmt.Errorf("carry: read the carried tree of %s: %w", run.ID, err)
	}
	st := treeState{
		Carried:   row.State == store.CarriedCarried || row.State == store.CarriedAskFirst,
		AskFirst:  row.State == store.CarriedAskFirst,
		TakenOver: row.State == store.CarriedTakenOver,
	}
	st.Mode, st.Reason, st.Liftable, st.Lifted, err = s.modeOf(ctx, run.ID, st.Carried)
	if err != nil {
		return off, err
	}
	return st, nil
}
