package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/fallback"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/quota"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type Subscription struct {
	Account domain.Account
	Label   string
	Refusal string
}

func (s *Scheduler) subscriptionRun(ctx context.Context, id domain.RunID, owner domain.MemberID) (*domain.Run, error) {
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, err
	}
	switch {
	case run.Harness == "codex" && run.AccountLogin.Added():
		return nil, fmt.Errorf("%w: a named Codex session cannot switch subscriptions", ErrInvalidTransition)
	case run.MemberID != owner:
		return nil, fmt.Errorf("%w: only the session owner can switch subscriptions", permissions.ErrDenied)
	case run.HomeMemberID == "" || (run.Mode != domain.LaunchACP && run.Mode != domain.LaunchTUI) ||
		(run.Harness != "claude" && run.Harness != "codex"):
		return nil, fmt.Errorf("%w: this session cannot switch subscriptions", ErrInvalidTransition)
	case run.Status != domain.RunRunning && run.Status != domain.RunNeedsAttention:
		return nil, fmt.Errorf("%w: the session is not running", ErrInvalidTransition)
	}
	return run, nil
}

func (s *Scheduler) SubscriptionChoices(ctx context.Context, id domain.RunID, owner domain.MemberID) ([]Subscription, error) {
	run, err := s.subscriptionRun(ctx, id, owner)
	if err != nil {
		return nil, err
	}
	if err = s.checkSubscriptionRun(ctx, run); err != nil {
		return nil, err
	}
	owners, err := s.cfg.Store.ListAccountOwners(ctx, owner)
	if err != nil {
		return nil, err
	}
	members := []domain.MemberID{owner}
	for _, member := range owners {
		if !member.Pending {
			members = append(members, member.ID)
		}
	}
	choices := []Subscription{}
	for _, member := range members {
		if _, err := fallback.ResolveLaunchAccountIn(ctx, s.cfg.Store, owner, string(member), runWorkspaces(run)); err != nil {
			if errors.Is(err, permissions.ErrDenied) {
				continue
			}
			return nil, err
		}
		logins, err := s.cfg.Store.ListAgentLogins(ctx, member, run.Harness)
		if err != nil {
			return nil, err
		}
		if len(logins) == 0 {
			logins = []domain.AgentLogin{{ID: domain.DefaultLogin, Shared: true, Automatic: true}}
		}
		for _, login := range logins {
			if run.Harness == "codex" && login.ID.Added() {
				continue
			}
			if owner != member && (!login.Shared || !login.Automatic) {
				continue
			}
			account := domain.Account{Member: member, Login: loginOf(login.ID)}
			if account == run.Account() {
				continue
			}
			choice := Subscription{Account: account, Label: s.accountLabel(ctx, account, run.Harness)}
			if err := s.checkSubscriptionLogin(ctx, run, account); err != nil {
				choice.Refusal = err.Error()
			}
			choices = append(choices, choice)
		}
	}
	return choices, nil
}

func (s *Scheduler) checkSubscription(ctx context.Context, run *domain.Run, account domain.Account) error {
	if err := s.checkSubscriptionRun(ctx, run); err != nil {
		return err
	}
	return s.checkSubscriptionLogin(ctx, run, account)
}

func (s *Scheduler) checkSubscriptionRun(ctx context.Context, run *domain.Run) error {
	if err := s.checkRunReach(ctx, run); err != nil {
		return err
	}
	if payer, err := s.LoginPayer(ctx, run.WorkspaceID, run.HomeMember(), run.Harness, run.Mode); err != nil {
		return err
	} else if payer != "" {
		return fmt.Errorf("no subscription would pay: %s", payer)
	}
	return nil
}

func (s *Scheduler) checkSubscriptionLogin(ctx context.Context, run *domain.Run, account domain.Account) error {
	if err := s.operatorLogin(run.MemberID, account, run.Harness); err != nil {
		return err
	}
	if run.Harness == "codex" && (run.AccountLogin.Added() || account.Login.Added()) {
		return errors.New("select a named Codex login only on a new session")
	}
	if err := s.machineAccount(ctx, run, account.Member); err != nil {
		return err
	}
	workspaces := runWorkspaces(run)
	members := slices.Compact([]domain.MemberID{run.MemberID, run.HomeMember(), runLauncher(run)})
	for _, member := range members {
		if err := fallback.ResolveLoginShared(ctx, s.cfg.Store, member, account, run.Harness, workspaces); err != nil {
			return err
		}
	}
	if slices.ContainsFunc(members, func(member domain.MemberID) bool { return member != account.Member }) {
		logins, err := s.cfg.Store.ListAgentLogins(ctx, account.Member, run.Harness)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(logins, func(login domain.AgentLogin) bool {
			return loginOf(login.ID) == account.Login && !login.Automatic
		}) {
			return fmt.Errorf("%w: the login is off for automatic use", permissions.ErrDenied)
		}
	}
	if run.ParentRunID != "" && !run.Detached {
		settings, err := s.cfg.Store.ChildSettings(ctx, run.MemberID)
		if err != nil {
			return err
		}
		if settings.Off.Covers(run.Harness, account.Member) {
			return fmt.Errorf("%w: that account is off for subsessions", permissions.ErrDenied)
		}
	}
	refusal, err := s.loginRefusal(ctx, run.HomeMember(), account, run.Harness, run.Permission == domain.PermissionIsolated)
	if err != nil {
		return err
	}
	if refusal != "" {
		return errors.New(refusal)
	}
	if err = s.checkSubscriptionCredential(ctx, run, account); err != nil {
		return err
	}
	allowed, err := s.FallbackLaunchable(ctx, run.HomeMember(), run.AccountMember(), account, run.Harness, run.Mode, run.Permission)
	if err == nil && !allowed {
		return errors.New("the login cannot run this agent in the session")
	}
	return err
}

func (s *Scheduler) checkSubscriptionCredential(ctx context.Context, run *domain.Run, account domain.Account) error {
	switch {
	case account.Login.Added():
		perUse, err := s.LoginPerUse(ctx, run.HomeMember(), account, run.Harness)
		if err != nil {
			return err
		}
		if perUse {
			return errors.New("the login is billed per use")
		}
	case s.cfg.Homes != nil && run.Harness == "claude":
		identity, err := s.cfg.Homes.DefaultIdentity(account.Member, run.Harness)
		if err != nil {
			return err
		}
		if identity.Kind != memberhome.LoginSubscription {
			return errors.New("the login does not hold a subscription")
		}
	case s.cfg.Homes != nil && run.Harness == "codex":
		file := quota.LoginFile(run.Harness)
		found, err := s.cfg.Homes.LoginFound(account.Member, []string{file})
		if err != nil {
			return err
		}
		if !found {
			return errors.New("the login is signed out")
		}
		data, err := s.cfg.Homes.ReadCredential(account.Member, file, maxSignInBytes)
		if err != nil {
			return err
		}
		if problem := quota.CodexSubscriptionProblem(data); problem != "" {
			return fmt.Errorf("~/%s: %s", file, problem)
		}
	}
	return nil
}

func (s *Scheduler) SwitchSubscription(ctx context.Context, id domain.RunID, owner domain.MemberID, target domain.Account, admit func(func() error) error) error {
	if _, err := s.subscriptionRun(ctx, id, owner); err != nil {
		return err
	}
	s.mu.Lock()
	entry := s.runs[id]
	starting := entry != nil && entry.starting != nil
	none := entry != nil && entry.noSandbox()
	if entry != nil {
		noteUseLocked(entry, time.Now().UTC())
	}
	s.mu.Unlock()
	switch {
	case starting:
		return errStarting
	case none:
		return s.switchNoSandbox(ctx, entry, owner, target, admit)
	}
	awake, err := s.holdAwake(ctx, id)
	if err != nil {
		return err
	}
	defer awake()
	if entry == nil {
		return fmt.Errorf("%w: the session has no live sandbox", ErrInvalidTransition)
	}
	if err = entry.lockLifecycle(ctx); err != nil {
		return err
	}
	var midTurn bool
	err = admit(func() error {
		run, runErr := s.subscriptionRun(ctx, id, owner)
		if runErr != nil {
			return runErr
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.usageMovableLocked(entry, run.Mode == domain.LaunchTUI) || entry.finalizing || entry.moving || entry.exitObserved || entry.accountSwap != nil {
			return fmt.Errorf("%w: the session cannot switch subscriptions in its current state", ErrInvalidTransition)
		}
		if ctxErr := s.superCtx.Err(); ctxErr != nil {
			return ctxErr
		}
		entry.finalizing, entry.moving, entry.moveFrom = true, true, entry.containerID
		entry.usageHeld = nil
		midTurn = run.Activity == domain.ActivityWorking || entry.asksMember() || s.worksUnderSuccessLocked(entry)
		s.wg.Add(1)
		return nil
	})
	entry.lifecycleMu.Unlock()
	if err != nil {
		return err
	}
	defer s.wg.Done()
	moveCtx, cancel := context.WithTimeout(s.superCtx, protocol.RunSubscriptionSwitchTimeout)
	defer cancel()
	outcome, reason := s.moveAccount(moveCtx, entry, accountMove{target: target, actor: owner, midTurn: midTurn})
	switch outcome {
	case usageContinued:
		return nil
	case usageShutdown:
		return s.superCtx.Err()
	case usageFailed:
		s.finalizeWithReason(entry, reason)
	default:
		s.releaseAccountMove(moveCtx, entry)
		s.acp.reportOpenError(id)
	}
	return fmt.Errorf("%w: %s", ErrInvalidTransition, reason)
}

// switchNoSandbox records target as the login of entry's session, which has
// no sandbox and so mounts none: the sandbox built for it next mounts
// target. It is checked as a move to target is, under the authorization
// mutex, and holds off a build until the row is written.
func (s *Scheduler) switchNoSandbox(ctx context.Context, entry *supervised, owner domain.MemberID, target domain.Account, admit func(func() error) error) error {
	id := entry.runID
	f := s.usageFallbackSeam()
	if f == nil {
		return fmt.Errorf("%w: usage fallback is not configured on this server", ErrInvalidTransition)
	}
	if err := f.AuthorizationMu.LockContext(ctx); err != nil {
		return err
	}
	defer f.AuthorizationMu.Unlock()
	if err := entry.lockLifecycle(ctx); err != nil {
		return err
	}
	defer entry.lifecycleMu.Unlock()
	var from domain.Account
	err := admit(func() error {
		run, err := s.subscriptionRun(ctx, id, owner)
		if err != nil {
			return err
		}
		s.mu.Lock()
		none := s.runs[id] == entry && entry.noSandbox()
		s.mu.Unlock()
		switch from = run.Account(); {
		case !none:
			return fmt.Errorf("%w: the session's sandbox started meanwhile; switch again", ErrInvalidTransition)
		case target == from:
			return fmt.Errorf("%w: the session is already on that subscription", ErrInvalidTransition)
		}
		for _, member := range slices.Compact([]domain.MemberID{run.HomeMember(), run.MemberID}) {
			if err = s.mayLaunch(ctx, member, runWorkspaces(run)); err != nil {
				return err
			}
		}
		if err = s.checkSubscription(ctx, run, target); err != nil {
			return err
		}
		perUse, err := s.LoginPerUse(ctx, run.HomeMember(), target, run.Harness)
		if err != nil {
			return err
		}
		if _, err = s.cfg.Store.SetRunAccount(ctx, id, target, perUse, store.RunAccountManualReason, time.Now().UTC()); err != nil {
			return fmt.Errorf("record the session's account: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.publishAccount(ctx, id, from)
	return nil
}
