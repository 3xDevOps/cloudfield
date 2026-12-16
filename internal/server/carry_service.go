package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/coord"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// newCarry builds the carry service: the store, and no refusal sink
// beyond the carry_refusals rows. While on, the store's carried marks
// mark runs and the launch rule marks new roots; while off, no run is
// marked and no launch is carried. Its requests show through the
// scheduler, a GitHub connection closes the member's login requests, and
// a held start asks its owner through it and starts again through the
// scheduler.
func (s *Server) newCarry(ctx context.Context, on bool) (*carry.Service, error) {
	var marks carry.Marks = carry.NoMarks{}
	if on {
		marks = s.db
		if err := s.db.StartCarrying(ctx, store.LaunchRule(time.Now)); err != nil {
			return nil, err
		}
	}
	svc := carry.NewService(s.db, marks, nil)
	svc.SetSessions(s.sched.CarrySessions())
	svc.SetStarter(s.sched)
	s.sched.SetCarryLoginWorked(svc.LoginWorked)
	s.sched.SetCarryStarts(svc)
	return svc, nil
}

// carryMail is svc as the coordination socket's mail rule, nil without one.
func carryMail(svc *carry.Service) coord.CarryMail {
	if svc == nil {
		return nil
	}
	return svc
}

// showCarryRequests shows every waiting carry request again once the
// scheduler recovered its sessions: their items live only in memory.
func (s *Server) showCarryRequests(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-s.sched.RecoveryReady():
	}
	if err := s.carry.ShowWaiting(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("server: show the waiting requests of carried sessions", "error", err)
	}
}
