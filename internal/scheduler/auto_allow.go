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
// it, and nobody else holds its control. Any failure to establish that
// leaves the request for a person.
func (s *Scheduler) autoAnswer(run domain.RunID, req acphost.Request) (acphost.AutoAnswer, bool) {
	ctx := context.Background()
	choice, err := s.autoAllowed(ctx, run)
	if err != nil {
		slog.Warn("scheduler: auto allow not applied; the request waits for a person", "run", run, "error", err)
		return acphost.AutoAnswer{}, false
	}
	if !choice.On {
		return acphost.AutoAnswer{}, false
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return acphost.AutoAnswer{}, false
	}
	name := string(choice.SetBy)
	if m, err := s.cfg.Store.GetMember(ctx, choice.SetBy); err == nil {
		name = m.DisplayName
	}
	// No record, no automatic answer.
	if _, err := s.cfg.Bus.Publish(ctx, events.Event{WorkspaceID: r.WorkspaceID, RunID: run, Payload: events.TimelinePayload{
		Kind: events.TimelineNote, Message: "allowed automatically (Always allow, turned on by " + name + "): " + req.Title,
	}}); err != nil {
		slog.Warn("scheduler: auto allow not applied: its timeline record failed; the request waits for a person", "run", run, "error", err)
		return acphost.AutoAnswer{}, false
	}
	return acphost.AutoAnswer{By: string(choice.SetBy), From: choice.From}, true
}

// autoAllowed is run's choice when it may answer now, and the zero value
// when it may not. It is read under the run's control admission, which
// turning it on and taking control both hold.
func (s *Scheduler) autoAllowed(ctx context.Context, run domain.RunID) (store.AutoAllow, error) {
	if s.cfg.Control == nil {
		return s.autoAllowedFor(ctx, run, "")
	}
	var choice store.AutoAllow
	err := s.cfg.Control.AdmitSnapshot(string(run), func(holder control.Snapshot, held bool) error {
		var controller domain.MemberID
		if held {
			controller = holder.MemberID
		}
		var err error
		choice, err = s.autoAllowedFor(ctx, run, controller)
		return err
	})
	return choice, err
}

// autoAllowedFor is autoAllowed while controller, if any, holds the run's
// control.
func (s *Scheduler) autoAllowedFor(ctx context.Context, run domain.RunID, controller domain.MemberID) (store.AutoAllow, error) {
	choice, err := s.cfg.Store.RunAutoAllow(ctx, run)
	if err != nil || !choice.On {
		return store.AutoAllow{}, err
	}
	setter, err := s.cfg.Store.GetMember(ctx, choice.SetBy)
	if errors.Is(err, store.ErrNotFound) {
		return store.AutoAllow{}, nil
	}
	if err != nil {
		return store.AutoAllow{}, err
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return store.AutoAllow{}, err
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		return store.AutoAllow{}, err
	}
	target := permissions.Target{Workspace: r.WorkspaceID, Owner: r.MemberID, Protected: r.Protected, SteerOthers: ws.SteerOthers}
	for _, repo := range r.Extras {
		target.Extra = append(target.Extra, repo.WorkspaceID)
	}
	if err := permissions.Check(permissions.Steer, permissions.ActorOf(setter), target); err != nil {
		if errors.Is(err, permissions.ErrDenied) || errors.Is(err, permissions.ErrNoAccess) {
			return store.AutoAllow{}, nil
		}
		return store.AutoAllow{}, err
	}
	if controller != "" && controller != choice.SetBy {
		return store.AutoAllow{}, nil
	}
	return choice, nil
}
