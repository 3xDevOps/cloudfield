package server

import (
	"context"
	"errors"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fallback"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/templates"
)

// Task templates and their cron schedules (). The cron loop fires
// templates unattended, which is why it re-checks the schedule creator's
// launch capability on every fire and launches through the same guarded
// controller the RPC handlers use.
func init() {
	registerService("templates", func(d Deps) (Service, error) {
		svc, err := templates.New(templates.Config{
			Store: d.Store,
			Bus:   d.Bus,
			Runs:  guardedRuns{ssh: d.SSH},
		})
		if err != nil {
			return nil, err
		}
		d.SSH.Services.Templates = svc
		return svc, nil
	})
}

// guardedRuns launches through the same controller the RPC handlers use,
// read at launch time rather than at build time so a template launch or a
// cron fire goes through every gate another service decorated it with -
// the workspace budget () above all - no matter which service was
// built first.
type guardedRuns struct{ ssh *sshd.Config }

func (g guardedRuns) LaunchWithOptions(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode, opts domain.LaunchOptions) (*domain.Run, error) {
	runs, ok := g.ssh.Runs.(sshd.RunLauncherWithOptions)
	if !ok {
		return nil, errors.New("templates: the session controller cannot launch with options")
	}
	if member != account || opts.RequestedAccount != "" && opts.RequestedAccount != member || len(opts.Fallback.Order) != 0 {
		return nil, errors.New("templates: only the launcher's own login is available")
	}
	if err := sshd.ApplyLaunchPrompts(ctx, g.ssh.Store, member, &opts); err != nil {
		return nil, err
	}
	logins, err := g.ssh.Store.ListAgentLogins(ctx, account, harness)
	if err != nil {
		return nil, err
	}
	check := func(login domain.LoginID) error {
		asked := fallback.ModelLaunch{Model: opts.Model, Payer: func() (string, error) {
			return g.ssh.Runs.LoginPayer(ctx, workspace, member, harness, mode)
		}}
		return asked.Check(ctx, g.ssh.Services.Usage, member, domain.Account{Member: member, Login: login}, harness)
	}
	if len(logins) == 0 {
		if err = check(""); err != nil {
			return nil, err
		}
		return runs.LaunchWithOptions(ctx, workspace, member, account, task, harness, mode, opts)
	}
	login, err := g.ssh.Runs.StartLogin(ctx, workspace, member, account, harness, mode, opts.Permission)
	if err != nil {
		return nil, err
	}
	if err = check(login); err != nil {
		return nil, err
	}
	// Hold the admission mutex until the row is stored so the selected
	// login cannot be removed between the check and launch.
	g.ssh.AuthorizationMu.Lock()
	unlock := sync.OnceFunc(g.ssh.AuthorizationMu.Unlock)
	defer unlock()
	again, err := g.ssh.Runs.StartLogin(ctx, workspace, member, account, harness, mode, opts.Permission)
	if err != nil {
		return nil, err
	}
	if again != login {
		return nil, errors.New("templates: the selected login changed; launch again")
	}
	opts.AccountLogin = login
	admitted := opts.Admitted
	opts.Admitted = func() {
		unlock()
		if admitted != nil {
			admitted()
		}
	}
	return runs.LaunchWithOptions(ctx, workspace, member, account, task, harness, mode, opts)
}
