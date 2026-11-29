package scheduler

import (
	"context"
	"errors"
	"log/slog"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// autoAnswer decides one permission request of run without a person: only
// while a person's choice covers the session, that person may still steer
// it, and nobody else holds its control. The choice is read and the answer
// recorded under the run's control admission, which turning it on and
// taking control both hold. Any failure to establish or record it leaves
// the request for a person.
func (s *Scheduler) autoAnswer(run domain.RunID, req acphost.Request, cancelled <-chan struct{}) (acphost.AutoAnswer, bool) {
	ctx := context.Background()
	var choice store.AutoAllow
	decide := func(controller domain.MemberID) error {
		var err error
		if choice, err = s.autoAllowedFor(ctx, run, controller); err != nil || !choice.On {
			return err
		}
		// A cancel holds this admission, so one that came first is seen
		// here and the turn's requests end cancelled, not allowed.
		select {
		case <-cancelled:
			choice = store.AutoAllow{}
			return nil
		default:
		}
		r, err := s.cfg.Store.GetRun(ctx, run)
		if err != nil {
			return err
		}
		name := string(choice.SetBy)
		if m, gerr := s.cfg.Store.GetMember(ctx, choice.SetBy); gerr == nil {
			name = m.DisplayName
		}
		// No record, no automatic answer.
		_, err = s.cfg.Bus.Publish(ctx, events.Event{WorkspaceID: r.WorkspaceID, RunID: run, Payload: events.TimelinePayload{
			Kind: events.TimelineNote, Message: "allowed automatically (Always allow, turned on by " + name + "): " + req.Title,
		}})
		return err
	}
	var err error
	if s.cfg.Control == nil {
		err = decide("")
	} else {
		err = s.cfg.Control.AdmitSnapshot(string(run), func(holder control.Snapshot, held bool) error {
			if held {
				return decide(holder.MemberID)
			}
			return decide("")
		})
	}
	if err != nil {
		slog.Warn("scheduler: auto allow not applied; the request waits for a person", "run", run, "error", err)
		return acphost.AutoAnswer{}, false
	}
	if !choice.On {
		return acphost.AutoAnswer{}, false
	}
	return acphost.AutoAnswer{By: string(choice.SetBy), From: choice.From}, true
}

// autoAllowedFor is autoAllowed while controller, if any, holds the run's
// control.
func (s *Scheduler) autoAllowedFor(ctx context.Context, run domain.RunID, controller domain.MemberID) (store.AutoAllow, error) {
	choice, err := s.cfg.Store.RunAutoAllow(ctx, run)
	if err != nil || !choice.On {
		return store.AutoAllow{}, err
	}
	if err := ChooserMaySteer(ctx, s.cfg.Store, choice.SetBy, run); err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, permissions.ErrDenied) || errors.Is(err, permissions.ErrNoAccess) {
			return store.AutoAllow{}, nil
		}
		return store.AutoAllow{}, err
	}
	// The choice and the right to steer were read apart. Unless the very
	// same choice still stands, an off and a new grant may have crossed,
	// and no moment had both.
	if again, err := s.cfg.Store.RunAutoAllow(ctx, run); err != nil || again != choice {
		return store.AutoAllow{}, err
	}
	if controller != "" && controller != choice.SetBy {
		return store.AutoAllow{}, nil
	}
	return choice, nil
}

// ChooserMaySteer is nil while member may steer run now. A choice member
// made answers nothing while it is not, and the session's record shows
// that choice suspended exactly then: both read this one check.
func ChooserMaySteer(ctx context.Context, st store.Store, member domain.MemberID, run domain.RunID) error {
	m, err := st.GetMember(ctx, member)
	if err != nil {
		return err
	}
	r, err := st.GetRun(ctx, run)
	if err != nil {
		return err
	}
	ws, err := st.GetWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		return err
	}
	target := permissions.Target{Workspace: r.WorkspaceID, Owner: r.MemberID, Protected: r.Protected, SteerOthers: ws.SteerOthers}
	for _, repo := range r.Extras {
		target.Extra = append(target.Extra, repo.WorkspaceID)
	}
	return permissions.Check(permissions.Steer, permissions.ActorOf(m), target)
}
