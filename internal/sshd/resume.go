package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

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
	if run.Status.Terminal() {
		s.authorizationMu.Lock()
		// Another resume may have reopened the session while this one waited
		// for the lock: it is then resumed open, never waiting on that build.
		if run, err = s.cfg.Store.GetRun(ctx, id); err == nil && run.Status.Terminal() {
			defer s.authorizationMu.Unlock()
			if perr = s.staleResume(ctx, run); perr != nil {
				return nil, perr
			}
			return s.reopen(ctx, member, run, p, method)
		}
		s.authorizationMu.Unlock()
		if err != nil {
			return nil, rpcError(err)
		}
	}
	if perr = s.staleResume(ctx, run); perr != nil {
		return nil, perr
	}
	if p.AccountMemberID != "" || p.Login != "" {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s is open, and only the resume of an ended session takes a login; change an open session's login with %s",
			method, id, protocol.MethodRunSubscriptionSwitch)}
	}
	if perr = s.admitAgentStart(ctx, member, id, method); perr != nil {
		return nil, perr
	}
	switch sandbox := s.cfg.Runs.Sandbox(id); {
	case sandbox.State == protocol.SandboxStarting:
	case released(sandbox):
		s.goStart(id, func(ctx context.Context) error { return s.cfg.Runs.Resume(ctx, id, member) })
	default:
		if err = s.cfg.Runs.Resume(ctx, id, member); err != nil {
			perr = s.agentStartError(ctx, err, id, method)
			// A paused session's resume waits for the awake session it
			// was refused; a sleeping one's wake waits in the scheduler.
			if s.cfg.Runs.Paused(id) && s.keepResume(ctx, run, member, method, p, err) {
				perr = &protocol.Error{Code: perr.Code, Message: perr.Message + resumeWaitsNote, Data: perr.Data}
			}
			return nil, perr
		}
		s.dropResume(id)
	}
	if run, err = s.cfg.Store.GetRun(ctx, id); err != nil {
		return nil, rpcError(err)
	}
	return protocol.RunResult{Run: s.runSnapshot(ctx, member, run)}, nil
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
			perr = &protocol.Error{Code: perr.Code, Message: perr.Message + resumeWaitsNote, Data: perr.Data}
		}
		return nil, perr
	}
	s.dropResume(run.ID)
	return protocol.RunResult{Run: s.runSnapshot(ctx, member, reopened)}, nil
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
// session, after a start that failed, or at the disk limit. During any
// other release the scheduler records the start, and the build begins once
// the release is done.
func (s *Server) startSandbox(run domain.RunID, member domain.MemberID) string {
	switch sandbox := s.cfg.Runs.Sandbox(run); {
	case sandbox.State == protocol.SandboxStarting:
		return ""
	case sandbox.State == protocol.SandboxReleasing && sandbox.ReleasedFor == protocol.ReleasedForDisk:
		return "the session's sandbox is being removed at its disk limit; only a person's Resume starts a new one"
	case sandbox.State == protocol.SandboxReleasing:
	case s.cfg.Runs.Paused(run):
		return "the session is paused; resume it to start its sandbox"
	case sandbox.ReleasedFor == protocol.ReleasedForDisk:
		return "the session's sandbox was removed at its disk limit (" + sandbox.Error + "); only a person's Resume starts a new one"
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
