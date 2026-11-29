package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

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
	choice, err := AutoAllowNow(ctx, s.cfg.Store, s.cfg.Bus, run)
	if err != nil || !choice.On {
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

// AutoAllowNow is the choice that covers run now. An on choice whose
// chooser may not steer run is ended first, for good: run's own row turns
// off naming the chooser, with a note on its timeline, and only a person
// choosing again turns it back on. A request, a read of the session's
// record and every change that can take the right away all end it here.
func AutoAllowNow(ctx context.Context, st store.Store, bus events.Bus, run domain.RunID) (store.AutoAllow, error) {
	for {
		choice, err := st.RunAutoAllow(ctx, run)
		if err != nil || !choice.On {
			return choice, err
		}
		err = ChooserMaySteer(ctx, st, choice.SetBy, run)
		if err == nil {
			return choice, nil
		}
		if !errors.Is(err, store.ErrNotFound) && !errors.Is(err, permissions.ErrDenied) && !errors.Is(err, permissions.ErrNoAccess) {
			return store.AutoAllow{}, err
		}
		at := time.Now()
		if err := st.EndRunAutoAllow(ctx, run, choice, at); errors.Is(err, store.ErrConflict) {
			// Someone chose anew since the read: judge that choice.
			continue
		} else if err != nil {
			return store.AutoAllow{}, err
		}
		r, err := st.GetRun(ctx, run)
		if err != nil {
			return store.AutoAllow{}, err
		}
		name := string(choice.SetBy)
		if m, gerr := st.GetMember(ctx, choice.SetBy); gerr == nil {
			name = m.DisplayName
		}
		if _, err := bus.Publish(ctx, events.Event{WorkspaceID: r.WorkspaceID, RunID: run, Payload: events.TimelinePayload{
			Kind: events.TimelineNote, Message: "Always allow was turned off: " + name + " may no longer steer this session",
		}}); err != nil {
			return store.AutoAllow{}, fmt.Errorf("record the end of Always allow on the timeline: %w", err)
		}
		return store.AutoAllow{From: domain.AutoAllowSession, AutoAllowRow: store.AutoAllowRow{
			RunID: run, SetBy: choice.SetBy, SetAt: at, Source: domain.AutoAllowSourceSteerLost}}, nil
	}
}

// EndLostAutoAllow ends, on every session an on choice may cover, closed
// ones included because they can be reopened, a choice whose chooser may no
// longer steer that session. The server runs it once at start, and each
// change that can take that right away runs it before it returns.
func EndLostAutoAllow(ctx context.Context, st store.Store, bus events.Bus) error {
	runs, err := st.AutoAllowCandidates(ctx)
	if err != nil {
		return fmt.Errorf("end the Always allow choices of members who may no longer steer: %w", err)
	}
	for _, run := range runs {
		if _, err := AutoAllowNow(ctx, st, bus, run); err != nil && !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("end Always allow on session %s if its member may no longer steer it: %w", run, err)
		}
	}
	return nil
}

// ChooserMaySteer is nil while member may steer run now: the one check of
// whether a choice member made may still cover run.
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
