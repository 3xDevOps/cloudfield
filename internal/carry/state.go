package carry

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// StateOf reads run's tree row for run's owner, then the mode its sandbox
// has. A run handed to its owner, or using another member's home, is
// carried for nobody and its sandbox mode is not known. Any read error is
// Mode off with the error. An ask_first tree runs in its sandbox's mode
// but is not carried for the Assistant.
func (s *Service) StateOf(ctx context.Context, run *domain.Run) (State, error) {
	off := State{Mode: ModeOff, Code: reason.NotCarried}
	if run.AdoptionNeeded || (run.HomeMemberID != "" && run.HomeMemberID != run.MemberID) {
		return off, nil
	}
	row, err := s.store.CarriedTreeOf(ctx, run.MemberID, run.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return off, fmt.Errorf("carry: read the carried tree of %s: %w", run.ID, err)
	}
	sandbox, why, liftable, lifted, err := s.modeOf(ctx, run.ID, true)
	if err != nil {
		return off, err
	}
	st := State{Mode: ModeOff, Sandbox: sandbox, Code: reason.NotCarried}
	switch {
	case row == nil:
	case row.State == store.CarriedCarried:
		st = State{Carried: true, Mode: sandbox, Sandbox: sandbox, Code: why, Liftable: liftable, Lifted: lifted}
	case row.State == store.CarriedAskFirst:
		st = State{Mode: sandbox, Sandbox: sandbox, Code: reason.Reason(store.CarriedAskFirst), Liftable: liftable, Lifted: lifted}
	case row.State == store.CarriedTakenOver:
		st.Code = reason.Reason(store.CarriedTakenOver)
	}
	return st, nil
}
