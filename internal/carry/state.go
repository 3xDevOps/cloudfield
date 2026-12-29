package carry

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// StateOf reads run's tree row for run's owner, then the mode its sandbox
// has. A run handed to its owner, or using another member's home, is
// carried for nobody and its sandbox mode is not known. Any read error is
// Mode off with the error. An ask_first tree runs in its sandbox's mode
// but is not carried for the Assistant.
func (s *Service) StateOf(ctx context.Context, run *domain.Run) (State, error) {
	st, _, err := s.stateOf(ctx, run)
	return st, err
}

// stateOf is StateOf with the tree row it read, nil for none.
func (s *Service) stateOf(ctx context.Context, run *domain.Run) (State, *store.CarriedTree, error) {
	off := State{Mode: ModeOff, Code: reason.NotCarried}
	if run.AdoptionNeeded || (run.HomeMemberID != "" && run.HomeMemberID != run.MemberID) {
		return off, nil, nil
	}
	row, err := s.store.CarriedTreeOf(ctx, run.MemberID, run.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return off, nil, fmt.Errorf("carry: read the carried tree of %s: %w", run.ID, err)
	}
	sandbox, why, liftable, lifted, err := s.modeOf(ctx, run.ID, true)
	if err != nil {
		return off, nil, err
	}
	st := State{Mode: ModeOff, Sandbox: sandbox, Code: reason.NotCarried}
	switch {
	case row == nil:
	case row.State == store.CarriedCarried:
		st = State{Carried: true, Mode: sandbox, Sandbox: sandbox, Code: why, Liftable: liftable, Lifted: lifted}
	case row.State == store.CarriedAskFirst:
		st = State{Mode: sandbox, Sandbox: sandbox, Code: reason.AskFirst, Liftable: liftable, Lifted: lifted}
	case row.State == store.CarriedTakenOver:
		st.Code = reason.TakenOver
	}
	return st, row, nil
}

// WireStillCarried is run's carried state as reader reads it while the
// server carries no session: only run's owner, reading as a member, reads
// it, and only for a session whose newest sandbox started confined, which
// still runs as a carried session; otherwise, or on a failed read, it is
// nil.
func (v *Reads) WireStillCarried(ctx context.Context, run *domain.Run) *protocol.RunCarryState {
	if v == nil || v.s == nil || v.reader.Run != "" || v.reader.Member != run.MemberID {
		return nil
	}
	if run.AdoptionNeeded || (run.HomeMemberID != "" && run.HomeMemberID != run.MemberID) {
		return nil
	}
	if !v.s.store.InCarryScope(run.ID) {
		return nil
	}
	if confined, err := v.s.Confined(ctx, run.ID); err != nil || !confined {
		return nil
	}
	return &protocol.RunCarryState{Mode: string(ModeConfined), StillCarried: true}
}

// WireCarry is run's carried state as reader reads it. Only run's owner,
// reading as a member, reads it, and only for a tree with a mark or a live
// root of their own that no mark carries and that started before they set
// up their Assistant, or after it where the launch rule carries a launch
// of theirs in its workspace now; otherwise, or on a failed read, it is
// nil.
func (v *Reads) WireCarry(ctx context.Context, run *domain.Run) *protocol.RunCarryState {
	if v == nil || v.s == nil || v.reader.Run != "" || v.reader.Member != run.MemberID {
		return nil
	}
	if run.AdoptionNeeded || (run.HomeMemberID != "" && run.HomeMemberID != run.MemberID) {
		return nil
	}
	st, row := State{Mode: ModeOff, Code: reason.NotCarried}, (*store.CarriedTree)(nil)
	if v.s.store.InCarryScope(run.ID) {
		var err error
		if st, row, err = v.s.stateOf(ctx, run); err != nil {
			return nil
		}
	}
	out := &protocol.RunCarryState{Mode: string(st.Mode)}
	root := run.ID
	if row != nil {
		root = row.RootRunID
	} else if run.ParentRunID != "" || run.Status.Terminal() {
		return nil
	} else if at, ok, serr := v.s.store.SetUpAt(ctx, run.MemberID); serr != nil || !ok {
		return nil
	} else if !run.CreatedAt.Before(at) {
		holds, herr := v.s.store.CarryRuleHolds(ctx, run.MemberID, run.WorkspaceID)
		if herr != nil || !holds {
			return nil
		}
		out.Ordinary = true
	}
	tree, err := v.s.store.CarryTree(ctx, root)
	if err != nil {
		return nil
	}
	if err := v.s.pauses(ctx, run, out); err != nil {
		return nil
	}
	out.Subsessions, out.Paused = len(tree)-1, len(out.PausedBy) > 0
	if row == nil {
		out.PreSetup = !out.Ordinary
		return out
	}
	out.Mark, out.Version, out.Liftable = row.State, row.Version, st.Liftable
	if st.Carried && st.Mode == ModeFallback {
		out.Reason = st.Code.Words()
		sb, err := v.s.store.NewestCarrySandbox(ctx, run.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil
		}
		out.Unconfined = err == nil && !sb.Confined
	}
	if st.Lifted {
		lift, held, err := v.s.store.CarryLifted(ctx, row.MemberID, row.RootRunID)
		if err != nil {
			return nil
		}
		if held {
			out.LiftedAt = lift.LiftedAt.UTC().Format(time.RFC3339Nano)
		}
	}
	return out
}

// pauses names in out the Pauses that hold for run's owner, in the order
// the strip names them: their own, that of a workspace run reaches, then
// the server's; and the first workspace, run's own then the rest it
// reaches, whose Pause holds.
func (s *Service) pauses(ctx context.Context, run *domain.Run, out *protocol.RunCarryState) error {
	if p, err := s.store.GetPause(ctx, run.MemberID); err != nil {
		return err
	} else if p != nil {
		out.PausedBy = append(out.PausedBy, "own")
	}
	for _, id := range append([]domain.WorkspaceID{run.WorkspaceID}, run.ExtraWorkspaces()...) {
		p, err := s.store.GetScopePause(ctx, store.WorkspaceScope(id))
		if err != nil {
			return err
		}
		if p == nil {
			continue
		}
		ws, err := s.store.GetWorkspace(ctx, id)
		if err != nil {
			return err
		}
		out.PausedBy = append(out.PausedBy, "workspace")
		out.PausedWorkspace, out.PausedElsewhere = ws.Name, id != run.WorkspaceID
		break
	}
	if p, err := s.store.GetScopePause(ctx, store.ServerScope); err != nil {
		return err
	} else if p != nil {
		out.PausedBy = append(out.PausedBy, "server")
	}
	return nil
}
