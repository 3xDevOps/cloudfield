package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

var errForeignAccount = fmt.Errorf("%w: sessions can only use the launcher's own login", permissions.ErrDenied)

func personalAccount(run *domain.Run) bool {
	return run.AccountMember() == runLauncher(run)
}

// workspaceRevokedReason starts the reason of a run that stopped because its
// launcher or the member whose home it mounts lost one of its workspaces.
const workspaceRevokedReason = "workspace access revoked: "

type accountMove struct {
	target  domain.Account
	actor   domain.MemberID
	midTurn bool
}

func (m accountMove) continuation(to string) string {
	return fmt.Sprintf("Your previous turn stopped because the session owner switched subscriptions. The session continues on %s's account. Continue the task where you stopped.", to)
}

func (s *Scheduler) stopRevokedRuns(ctx context.Context) {
	runs, err := s.cfg.Store.ListActiveRuns(ctx)
	if err != nil {
		slog.Warn("scheduler: list sessions on revoked workspaces", "error", err)
		return
	}
	for _, run := range runs {
		s.mu.Lock()
		entry := s.runs[run.ID]
		none := entry != nil && entry.noSandbox()
		s.mu.Unlock()
		if entry == nil || none {
			continue
		}
		revoked, err := s.accountRevoked(ctx, run)
		if err != nil {
			slog.Warn("scheduler: check the session's workspace access", "run", run.ID, "error", err)
			continue
		}
		if revoked {
			s.goMove(func() { s.stopRevokedRun(entry) })
		}
	}
}

func (s *Scheduler) accountRevoked(ctx context.Context, run *domain.Run) (bool, error) {
	return revokedBy(s.resolveRunAccount(ctx, run))
}

func revokedBy(err error) (bool, error) {
	switch {
	case errors.Is(err, permissions.ErrDenied) || errors.Is(err, store.ErrNotFound):
		return true, nil
	case err != nil:
		return false, err
	}
	return false, nil
}

func (s *Scheduler) resolveRunAccount(ctx context.Context, run *domain.Run) error {
	if !personalAccount(run) {
		return errForeignAccount
	}
	return s.checkRunReach(ctx, run)
}

func (s *Scheduler) checkRunReach(ctx context.Context, run *domain.Run) error {
	members := []domain.MemberID{runLauncher(run)}
	if home := run.HomeMember(); home != members[0] {
		members = append(members, home)
	}
	for _, id := range members {
		m, err := s.cfg.Store.GetMember(ctx, id)
		if err != nil {
			return err
		}
		reach := permissions.ActorOf(m)
		for _, ws := range runWorkspaces(run) {
			if !reach.Reaches(ws) {
				return fmt.Errorf("%w: member %s has no access to workspace %s", permissions.ErrDenied, id, ws)
			}
		}
	}
	return nil
}

// runLauncher is who launched the run. A row from before shares were
// narrowed records no launcher; its owner stands in.
func runLauncher(run *domain.Run) domain.MemberID {
	if run.HomeMemberID != "" {
		return run.HomeMemberID
	}
	return run.MemberID
}

func runWorkspaces(run *domain.Run) []domain.WorkspaceID {
	out := []domain.WorkspaceID{run.WorkspaceID}
	for _, repo := range run.Extras {
		out = append(out, repo.WorkspaceID)
	}
	return out
}

func (s *Scheduler) stopRevokedRun(entry *supervised) {
	entry.lifecycleMu.Lock()
	s.mu.Lock()
	claimed := s.runs[entry.runID] == entry && entry.containerID != "" && !entry.destroyPending &&
		!entry.killRequested && !entry.finalizing && !entry.exitObserved && !entry.moving &&
		!entry.evidencePending && !entry.reportFinishing &&
		(entry.status == domain.RunRunning || entry.status == domain.RunNeedsAttention)
	if claimed {
		entry.finalizing, entry.moving, entry.moveFrom = true, true, entry.containerID
		entry.rechecking = true
		entry.usageHeld = nil
	}
	s.mu.Unlock()
	entry.lifecycleMu.Unlock()
	if !claimed {
		return
	}
	ctx, cancel := context.WithTimeout(s.superCtx, usageMoveTimeout)
	defer cancel()
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	revoked := err == nil
	var authErr error
	if err == nil {
		authErr = s.resolveRunAccount(ctx, run)
		revoked, err = revokedBy(authErr)
	}
	if err != nil || !revoked {
		if err != nil {
			slog.Warn("scheduler: recheck the session's workspace access", "run", entry.runID, "error", err)
		}
		s.releaseAccountMove(ctx, entry)
		return
	}
	s.stopRevoked(ctx, entry, workspaceRevokedReason+authErr.Error())
}

func (s *Scheduler) releaseAccountMove(ctx context.Context, entry *supervised) {
	finalized, limit := s.releaseMoveClaim(entry)
	s.mu.Lock()
	acp := entry.acp
	// A report the run accepted since the release is newer.
	replay := limit != nil && entry.usageReplay == limit
	if replay && acp && !finalized {
		entry.usageReplay = nil
		s.setUsageLimitLocked(entry, limit.Reason)
	}
	s.mu.Unlock()
	switch {
	case finalized:
	case limit != nil && acp && replay:
		s.resumeUsageReport(entry)
	case limit != nil && acp:
		s.clearUsageLimit(entry)
	case limit != nil:
		current := func(e *supervised) bool { return e.usageReplay == limit }
		taken, rerr := s.handleTerminalLimit(ctx, entry.runID, *limit, current)
		if !taken && rerr == nil {
			var newSession *supervised
			newSession, rerr = s.applyAgentReportIf(ctx, entry.runID, *limit, current)
			if newSession != nil {
				s.recordAgentSession(ctx, newSession)
			}
		}
		if rerr != nil {
			slog.Warn("scheduler: report the usage limit an account move held", "run", entry.runID, "error", rerr)
		}
	default:
		if swap := s.acp.owedContinuation(entry); swap != nil {
			s.goMove(func() { s.acp.sendContinuation(entry, swap) })
		}
	}
}

func (s *Scheduler) stopRevoked(ctx context.Context, entry *supervised, reason string) {
	if s.superCtx.Err() != nil {
		return
	}
	s.mu.Lock()
	cid := entry.containerID
	s.mu.Unlock()
	if err := s.prepareDevelopmentClose(ctx, entry.runID); err != nil {
		slog.Warn("scheduler: close the revoked session's development resources", "run", entry.runID, "error", err)
	}
	if err := s.cfg.Runtime.Stop(ctx, cid, s.cfg.StopGrace); err != nil && !errors.Is(err, runtime.ErrNotFound) {
		slog.Warn("scheduler: stop the session after access was revoked", "run", entry.runID, "error", err)
	}
	s.finalizeWithReason(entry, reason)
}
