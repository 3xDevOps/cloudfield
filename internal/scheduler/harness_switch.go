package scheduler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// A keeper and its reset can reach disk before the new conversation is
// committed. The run row decides which side of the switch to recover.
type harnessIntent struct {
	Target       string    `json:"target"`
	PreviousMode string    `json:"previous_mode"`
	Since        time.Time `json:"since"`
}

type harnessSwitch struct {
	acphost.AgentChange
	command      *agentCommand
	releaseOwner func()
}

// SwitchHarness starts a new Enhanced conversation in the existing sandbox.
// Until session/new succeeds the run still records the previous agent, so
// a failed start or a server restart can reopen the previous conversation.
func (s *Scheduler) SwitchHarness(ctx context.Context, id domain.RunID, actor domain.MemberID, target string, carry bool, admit func(func() error) error) error {
	awake, err := s.holdAwakeNow(id)
	if err != nil {
		return err
	}
	defer awake()
	s.mu.Lock()
	entry := s.runs[id]
	s.mu.Unlock()
	if entry == nil {
		return fmt.Errorf("%w: the session has no live sandbox", ErrInvalidTransition)
	}
	if err = entry.lockLifecycle(ctx); err != nil {
		return err
	}
	defer entry.lifecycleMu.Unlock()
	if err = s.optionsAnswered(id); err != nil {
		return err
	}
	release, err := s.tryHoldOwnership(id)
	if err != nil {
		return err
	}
	change := &harnessSwitch{AgentChange: acphost.AgentChange{Harness: target, CarryContext: carry}, releaseOwner: release}
	err = admit(func() error {
		run, checkErr := s.cfg.Store.GetRun(ctx, id)
		if checkErr != nil {
			return checkErr
		}
		switch {
		case run.MemberID != actor:
			return fmt.Errorf("%w: only the session owner can switch agents", permissions.ErrDenied)
		case run.Mode != domain.LaunchACP || run.Spare || run.ParentRunID != "":
			return fmt.Errorf("%w: switch agents in an Enhanced session, not a subsession", ErrInvalidTransition)
		case run.Permission == domain.PermissionIsolated:
			return fmt.Errorf("%w: an Isolated session keeps only its original agent's login up to date; launch a new session instead", ErrInvalidTransition)
		case run.HomeMemberID != actor || run.AccountMember() != actor || run.AccountLogin.Added():
			return fmt.Errorf("%w: switching agents needs your own home and default login", ErrInvalidTransition)
		case run.Harness == target:
			return fmt.Errorf("%w: this session already runs %s", ErrInvalidTransition, target)
		}
		if checkErr = s.mayLaunch(ctx, actor, runWorkspaces(run)); checkErr != nil {
			return checkErr
		}
		defer s.LockLogins(actor)()
		change.Previous = run.Harness
		change.command, checkErr = s.switchCommand(ctx, run, target)
		if checkErr != nil {
			return checkErr
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		switch {
		case s.cfg.ScopedSessions || entry.scoped || entry.confined.Confined:
			return fmt.Errorf("%w: this sandbox mounts only its original agent's files", ErrInvalidTransition)
		case entry.sharedVMRefusalLocked("switch agents") != "":
			return fmt.Errorf("%w: %s", ErrInvalidTransition, entry.sharedVMRefusalLocked("switch agents"))
		case !s.usageMovableLocked(entry, false) || entry.launchMode != domain.LaunchACP || entry.finalizing || entry.moving || entry.exitObserved || entry.accountSwap != nil || entry.usageLimit != "":
			return fmt.Errorf("%w: the session cannot switch agents in its current state", ErrInvalidTransition)
		case s.acp.starting(id):
			return fmt.Errorf("%w: the agent is still starting", ErrInvalidTransition)
		}
		noteUseLocked(entry, time.Now().UTC())
		entry.switching, entry.switchTarget = domain.LaunchACP, target
		return nil
	})
	if err != nil {
		release()
		return err
	}
	ctx = context.WithoutCancel(ctx)
	event := events.RunModePayload{Mode: domain.LaunchACP, Previous: domain.LaunchACP, Switching: domain.LaunchACP, Reason: "Switching to " + target + "…"}
	s.publishMode(ctx, entry, actor, event)
	err = s.acp.switchHarness(ctx, entry, change)
	s.mu.Lock()
	entry.switching, entry.switchTarget = "", ""
	s.mu.Unlock()
	event.Switching, event.Reason = "", ""
	if err != nil {
		err = fmt.Errorf("switch to %s: %w", target, err)
		event.Reason = err.Error()
	}
	s.publishMode(ctx, entry, actor, event)
	s.acp.wakeIdle(id)
	s.unpark(id)
	return err
}

func (s *Scheduler) switchCommand(ctx context.Context, run *domain.Run, target string) (*agentCommand, error) {
	owner := run.MemberID
	profile, argv, err := s.launchProfile(ctx, owner, owner, target)
	if err != nil {
		return nil, err
	}
	// The running VM cannot add a state disk mount. Opening a WAL
	// database on the shared home file service can corrupt it.
	if s.sessionVMs() && len(profile.VMState) != 0 {
		return nil, fmt.Errorf("%w: %s needs its own database mount; launch a new session instead", ErrInvalidTransition, target)
	}
	if s.cfg.Homes != nil {
		installed, lookErr := s.adapterInstalled(owner, owner, profile, argv)
		if lookErr != nil {
			return nil, fmt.Errorf("look for the agent's ACP server: %w", lookErr)
		}
		if !installed {
			return nil, ErrAdapterNotInstalled
		}
	}
	login, err := s.StartLogin(ctx, run.WorkspaceID, owner, owner, target, domain.LaunchACP, run.Permission)
	if err != nil {
		return nil, err
	}
	if login.Added() {
		return nil, fmt.Errorf("%w: %s needs a different login mounted; launch a new session instead", ErrInvalidTransition, target)
	}
	if err = s.checkLogin(ctx, run.WorkspaceID, owner, owner, target, profile, domain.LaunchACP); err != nil {
		return nil, err
	}
	if err = s.operatorLogin(owner, run.Account(), target); err != nil {
		return nil, err
	}
	next := *run
	next.AccountLoginPerUse, err = s.LoginPerUse(ctx, owner, run.Account(), target)
	if err != nil {
		return nil, err
	}
	next.Harness, next.HarnessSessionID = target, ""
	next.Model, next.RefusedModel, next.ModelError, next.Effort = "", "", "", ""
	return s.acp.commandFor(&next, profile, argv)
}

// Only apply the adapter's own settings. The sandbox keeps its launch-time
// environment; switching agents must not reapply unrelated workspace secrets.
func (s *Scheduler) adapterEnvironment(ctx context.Context, run *domain.Run, profile harness.Profile) ([]string, error) {
	env, err := s.harnessEnvironment(ctx, run, profile, run.Model)
	if err != nil {
		return nil, err
	}
	maps.DeleteFunc(env, func(k, _ string) bool {
		_, fixed := profile.Env[k]
		_, permission := profile.PermissionEnv[k]
		_, model := profile.ModelEnv[k]
		return !fixed && !permission && !model && !slices.Contains(profile.EnvPassthrough, k)
	})
	for _, name := range envname.Names(coordtransport.HarnessEnv) {
		env[name] = run.Harness
	}
	return runtime.EnvList(env), nil
}

func (d *acpDriver) switchHarness(ctx context.Context, entry *supervised, change *harnessSwitch) error {
	defer d.lockOp(entry.runID)()
	defer d.needGuest(entry)()
	err := d.openAgent(ctx, entry, openSwitch, change)
	if err != nil {
		d.s.mu.Lock()
		if entry.harnessIntent != nil {
			entry.agentKeeper = nil
		}
		d.s.mu.Unlock()
		d.connectLocked(ctx, entry, openRestore)
		if restore := d.openError(entry.runID); restore != nil {
			return errors.Join(err, fmt.Errorf("restore %s: %w", change.Previous, restore))
		}
	}
	d.report(entry.runID, agentstatus.Report{
		State: agentstatus.Idle, Reason: agentstatus.ReasonIdle,
		InputUpdates: []domain.RunInputUpdate{{Operation: "replace", Requests: []domain.RunInputRequest{}}},
	})
	return err
}
