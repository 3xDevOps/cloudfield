package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/fallback"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func (s *Server) runResume(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	return s.resume(ctx, member, params, protocol.MethodRunResume)
}

func (s *Server) runRelaunch(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	return s.resume(ctx, member, params, protocol.MethodRunRelaunch)
}

// resume brings a session back to work in whatever state it is: an ended
// one is reopened, which needs what a launch needs, and an open one is
// woken, un-paused or has its agent started. It never waits for the build
// of a sandbox, which outlasts the dashboard gateway's bound on a call:
// the session's sandbox block and run.sleep events report the build.
func (s *Server) resume(ctx context.Context, member domain.MemberID, params json.RawMessage, method string) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunResumeParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" {
		return nil, invalidParams("run_id is required")
	}
	id := domain.RunID(p.RunID)
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, rpcError(err)
	}
	hold, admin, perr := s.admitHeld(ctx, member, id)
	if perr != nil {
		return nil, perr
	}
	if try := resumeTryFrom(ctx); try != nil {
		if admin != try.wait.admin || (admin && (hold.Run != id || hold.Rev != try.wait.holdRev)) {
			try.stale = true
			return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: "the hold on the session changed"}
		}
	}
	// An admin's resume ends the detector's hold it was let through only
	// once it has worked, even if its caller has gone by then. One that
	// did not end the hold leaves the session frozen.
	endHold := func(context.Context) error { return nil }
	if admin {
		ctx = scheduler.WithAdminResume(ctx, hold)
		actor := scheduler.HoldActor{Member: member, Hold: hold}
		actor.Via, actor.ConnectorID, actor.Client = auditVia(ctx)
		endHold = func(ctx context.Context) error {
			return s.cfg.Holds.ReleaseOperatorHold(context.WithoutCancel(ctx), id, actor, "")
		}
	}
	res, started, perr := s.resumeRun(ctx, member, run, p, method, endHold)
	if perr == nil && !started {
		if err = endHold(ctx); err != nil {
			perr = rpcError(err)
		}
	}
	if perr != nil {
		if admin {
			s.freezeHeld(ctx, id)
		}
		return nil, perr
	}
	return res, nil
}

func (s *Server) freezeHeld(ctx context.Context, run domain.RunID) {
	if err := s.cfg.Holds.FreezeHeld(context.WithoutCancel(ctx), run); err != nil {
		slog.Warn("sshd: freeze a held session after a resume that did not end its hold", "run", run, "error", err)
	}
}

// resumeRun resumes run. It reports true when the sandbox starts after the
// call returns: that start then ends the hold itself.
func (s *Server) resumeRun(ctx context.Context, member domain.MemberID, run *domain.Run, p protocol.RunResumeParams, method string, endHold func(context.Context) error) (any, bool, *protocol.Error) {
	id := run.ID
	var err error
	var perr *protocol.Error
	if run.Status.Terminal() {
		s.authorizationMu.Lock()
		// Another resume may have reopened the session while this one waited
		// for the lock: it is then resumed open, never waiting on that build.
		if run, err = s.cfg.Store.GetRun(ctx, id); err == nil && run.Status.Terminal() {
			defer s.authorizationMu.Unlock()
			if perr = s.staleResume(ctx, run); perr != nil {
				return nil, false, perr
			}
			if perr = readmitResume(ctx); perr != nil {
				return nil, false, perr
			}
			var res any
			res, perr = s.reopen(ctx, member, run, p, method)
			return res, false, perr
		}
		s.authorizationMu.Unlock()
		if err != nil {
			return nil, false, rpcError(err)
		}
	}
	if perr = s.staleResume(ctx, run); perr != nil {
		return nil, false, perr
	}
	if p.AccountMemberID != "" || p.Login != "" {
		return nil, false, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s is open, and only the resume of an ended session takes a login; change an open session's login with %s",
			method, id, protocol.MethodRunSubscriptionSwitch)}
	}
	if perr = s.admitAgentStart(ctx, member, id, method); perr != nil {
		return nil, false, perr
	}
	started := false
	switch sandbox := s.cfg.Runs.Sandbox(id); {
	// A launch may be paused at any step, which the scheduler's resume ends.
	case sandbox.State == protocol.SandboxStarting && run.Status != domain.RunProvisioning:
	case released(sandbox):
		started = true
		hold, admin := scheduler.AdminResume(ctx)
		s.goStart(id, func(ctx context.Context) error {
			if admin {
				ctx = scheduler.WithAdminResume(ctx, hold)
			}
			startErr := s.cfg.Runs.Resume(ctx, id, member)
			if startErr == nil {
				startErr = endHold(ctx)
			}
			if startErr != nil && admin {
				s.freezeHeld(ctx, id)
			}
			return startErr
		})
	default:
		if err = s.cfg.Runs.Resume(ctx, id, member); err != nil {
			perr = s.agentStartError(ctx, err, id, method)
			// A paused session's resume waits for the awake session it
			// was refused; a sleeping one's wake waits in the scheduler.
			if s.cfg.Runs.Paused(id) && s.keepResume(ctx, run, member, method, p, err) {
				perr = waitingRefusal(perr)
			}
			return nil, false, perr
		}
		s.endResume(ctx, id, nil)
	}
	if run, err = s.cfg.Store.GetRun(ctx, id); err != nil {
		return nil, false, rpcError(err)
	}
	return protocol.RunResult{Run: s.runSnapshot(ctx, member, run)}, started, nil
}

// reopen resumes ended session run for member. The caller holds
// authorizationMu, and every authorization fact is resolved under it, on
// the row the scheduler reopens, so a revocation cannot commit between the
// checks and the reopening.
func (s *Server) reopen(ctx context.Context, member domain.MemberID, run *domain.Run, p protocol.RunResumeParams, method string) (any, *protocol.Error) {
	opts := scheduler.ResumeOptions{Detach: p.Detach}
	if p.AccountMemberID != "" || p.Login != "" {
		if run.Harness == "codex" && (run.AccountLogin.Added() || domain.LoginID(p.Login).Added()) {
			return nil, invalidParams("select a named Codex login only on a new session")
		}
		login, perr := s.launchLogin(ctx, run.WorkspaceID, member, domain.MemberID(p.AccountMemberID), run.Harness, p.Login, run.Mode.Reopened(), run.Permission)
		if perr != nil {
			return nil, perr
		}
		opts.Account = &domain.Account{Member: cmp.Or(domain.MemberID(p.AccountMemberID), member), Login: login}
	}
	opts.Allowed = func(ended *domain.Run) error {
		return s.reopenAllowed(ctx, member, ended, method, opts.Account, p.Detach)
	}
	reopened, err := s.cfg.Runs.ResumeSession(ctx, run.ID, member, opts)
	if err != nil {
		perr := rpcError(err)
		if s.keepResume(ctx, run, member, method, p, err) {
			perr = waitingRefusal(perr)
		}
		return nil, perr
	}
	s.endResume(ctx, run.ID, nil)
	return protocol.RunResult{Run: s.runSnapshot(ctx, member, reopened)}, nil
}

// ReopenReturned opens ended subsession child again, or starts the sandbox of
// one that is open with none, for a message of its parent, under every check a Resume by the subsession's owner passes; with
// check it only answers whether they pass.
func (s *Server) ReopenReturned(ctx context.Context, child *domain.Run, parent domain.RunID, check bool) error {
	const method = protocol.MethodCoordSend
	if err := s.authorizationMu.LockContext(ctx); err != nil {
		return err
	}
	unlock := sync.OnceFunc(s.authorizationMu.Unlock)
	defer unlock()
	allowed := func(ended *domain.Run) error {
		if ended.MemberID != child.MemberID {
			return &protocol.Error{Code: protocol.CodeDenied, Message: "the subsession has another owner now"}
		}
		return s.reopenAllowed(ctx, ended.MemberID, ended, method, nil, false)
	}
	if check {
		return allowed(child)
	}
	if !child.Status.Terminal() {
		// It is open, and its last sandbox did not start.
		if err := allowed(child); err != nil {
			return err
		}
		// The start lasts as long as its setup script.
		unlock()
		return s.cfg.Runs.Resume(ctx, child.ID, child.MemberID)
	}
	_, err := s.cfg.Runs.ResumeSession(ctx, child.ID, child.MemberID, scheduler.ResumeOptions{Allowed: allowed, ForParent: parent})
	return err
}

// reopenAllowed refuses member's resume of ended session ended: they steer
// it and may launch in each of its workspaces, the member whose home its
// sandbox mounts still reaches them, and the login it starts on, chosen or
// the one it records, is theirs to use. A subsession's tie to its parent
// may refuse it too.
func (s *Server) reopenAllowed(ctx context.Context, member domain.MemberID, ended *domain.Run, method string, chosen *domain.Account, detach bool) error {
	denied := func(format string, args ...any) error {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": " + fmt.Sprintf(format, args...)}
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return err
	}
	target, err := resolveRunTarget(ctx, s.cfg.Store, ended.ID)
	if err != nil {
		return err
	}
	if cerr := permissions.Check(permissions.Steer, actor, target); cerr != nil {
		return denied("%s", cerr)
	}
	workspaces := runWorkspaces(ended)
	if cerr := checkLaunchIn(actor, workspaces); errors.Is(cerr, permissions.ErrDenied) {
		return denied("%s", cerr)
	} else if cerr != nil {
		return cerr
	}
	// The sandbox mounts its launcher's home, which a handoff does not
	// change.
	if home := ended.HomeMember(); home != member {
		owner, herr := s.cfg.Store.GetMember(ctx, home)
		if errors.Is(herr, store.ErrNotFound) {
			return denied("%s, whose home the session uses, is no longer a member", home)
		}
		if herr != nil {
			return herr
		}
		reach := permissions.ActorOf(owner)
		for _, ws := range workspaces {
			if !reach.Reaches(ws) {
				return denied("%s, whose home the session uses, has no access to workspace %s", home, ws)
			}
		}
	}
	if _, err = fallback.ResolveRunResume(ctx, s.cfg.Store, member, ended, workspaces, chosen); err != nil {
		return err
	}
	// As on a launch: a named login is refused when a variable or a
	// setting would pay in its place.
	if chosen != nil && chosen.Login.Added() {
		paidBy, payerErr := s.cfg.Runs.LoginPayer(ctx, ended.WorkspaceID, ended.HomeMember(), ended.Harness, ended.Mode.Reopened())
		if payerErr != nil || paidBy != "" {
			return cmp.Or(payerErr, scheduler.EnvironmentPays(chosen.Login, paidBy))
		}
	}
	if s.cfg.Services.Children == nil {
		return nil
	}
	return s.cfg.Services.Children.Resume(ctx, ended, detach, chosen)
}

// endedRefusal answers a call that works on an open session only: nothing
// but a resume reopens an ended one.
func endedRefusal(method string, run domain.RunID) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %[2]s has ended; resume it first with %s (cloudfield resume %[2]s)", method, run, protocol.MethodRunResume)}
}

// released reports a sandbox that went, or is going, while its session
// stays open.
func released(sandbox scheduler.SandboxState) bool {
	return sandbox.State == protocol.SandboxReleasing || sandbox.State == protocol.SandboxNone && sandbox.ReleasedAt != nil
}

// noSandbox reports that the scheduler holds run open with no sandbox to
// act in: none, one being released, or one a build is still making.
func (s *Server) noSandbox(run domain.RunID) bool {
	sandbox := s.cfg.Runs.Sandbox(run)
	return sandbox.State == protocol.SandboxStarting || released(sandbox)
}

// startSandbox starts the build of a sandbox for run, which has none, for a
// call of member that does not wait for it, and returns why none starts:
// empty once one is starting. Only a resume starts one for a paused
// session, or after a start that failed. During a release the scheduler
// records the start, and the build begins once the release is done.
func (s *Server) startSandbox(run domain.RunID, member domain.MemberID) string {
	switch sandbox := s.cfg.Runs.Sandbox(run); {
	case sandbox.State == protocol.SandboxStarting:
		return ""
	case sandbox.State == protocol.SandboxReleasing:
	case s.cfg.Runs.Paused(run):
		return "the session is paused; resume it to start its sandbox"
	case sandbox.Error != "":
		return "the session's sandbox did not start; resume the session to try again: " + sandbox.Error
	}
	s.goStart(run, func(ctx context.Context) error { return s.cfg.Runs.WakeRun(ctx, run, member) })
	return ""
}

// goStart runs start, a call that builds run's sandbox, after the caller
// answered. The scheduler keeps the build's own failure on the session.
func (s *Server) goStart(run domain.RunID, start func(context.Context) error) {
	ctx := s.authCtx()
	go func() {
		if err := start(ctx); err != nil {
			slog.Info("sshd: the sandbox a call asked for did not start", "run", run, "error", err)
		}
	}()
}

// needSandbox refuses method, a call that acts in run's sandbox and cannot
// wait for one, while the session is open with none; the first such call
// starts the build.
func (s *Server) needSandbox(run domain.RunID, member domain.MemberID, method string) *protocol.Error {
	if !s.noSandbox(run) {
		return nil
	}
	wait := "the session's sandbox is starting; try again when it is up"
	if s.cfg.Runs.Sandbox(run).State == protocol.SandboxReleasing {
		wait = "the session's sandbox is being released, and a new one starts once that is done; try again when it is up"
	}
	why := cmp.Or(s.startSandbox(run, member), wait)
	return &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": " + why}
}

// runWake wakes a sleeping session, and starts the build for one with no
// sandbox without waiting for it.
func (s *Server) runWake(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	id, perr := runIDParams(params)
	if perr != nil {
		return nil, perr
	}
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, rpcError(err)
	}
	switch {
	case run.Status.Terminal():
		return nil, endedRefusal(protocol.MethodRunWake, id)
	case s.noSandbox(id):
		if why := s.startSandbox(id, member); why != "" {
			return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: protocol.MethodRunWake + ": " + why}
		}
	default:
		if err = s.cfg.Runs.WakeRun(ctx, id, member); err != nil {
			return nil, rpcError(err)
		}
	}
	return struct{}{}, nil
}

// OperatorHolds is the part of the scheduler that keeps the operator's
// holds on single sessions.
type OperatorHolds interface {
	OperatorHold(run domain.RunID) (store.RunHold, bool)
	ReleaseOperatorHold(ctx context.Context, run domain.RunID, admin scheduler.HoldActor, reason string) error
	FreezeHeld(ctx context.Context, run domain.RunID) error
}

// admitHeld refuses a resume of a session the operator holds, except an
// admin's of one a detector caused to be held: it then reports true and
// that hold.
func (s *Server) admitHeld(ctx context.Context, member domain.MemberID, run domain.RunID) (store.RunHold, bool, *protocol.Error) {
	holds := s.cfg.Holds
	if holds == nil {
		return store.RunHold{}, false, nil
	}
	h, held := holds.OperatorHold(run)
	if !held {
		return store.RunHold{}, false, nil
	}
	refusal := &scheduler.HeldError{Hold: h}
	if h.Source != store.HoldDetector {
		return h, false, &protocol.Error{Code: protocol.CodeInvalidState, Message: refusal.Error()}
	}
	m, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return h, false, rpcError(err)
	}
	if !m.Role.Admin() {
		return h, false, &protocol.Error{Code: protocol.CodeDenied, Message: refusal.Error()}
	}
	return h, true, nil
}
