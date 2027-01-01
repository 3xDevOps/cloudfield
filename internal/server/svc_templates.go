package server

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fallback"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/secretstore"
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
			Keys:  secretstore.New(filepath.Join(d.DataDir, "trigger-keys")),
			Notify: func(ctx context.Context, run domain.RunID, body, key string, wake bool) error {
				c, err := d.Runs.RequireCoordination()
				if err != nil {
					return err
				}
				inbox, ok := c.(interface {
					Notify(ctx context.Context, from, to domain.RunID, body, correlation, key string) error
					NotifyQuiet(ctx context.Context, run domain.RunID, body, key string) (string, error)
				})
				if !ok {
					return errors.New("templates: coordination takes no notices")
				}
				if wake {
					return inbox.Notify(ctx, run, run, body, "", key)
				}
				_, err = inbox.NotifyQuiet(ctx, run, body, key)
				return err
			},
			RefusedForNow: func(err error) bool {
				return scheduler.IsCapacityRefusal(err) || errors.Is(err, scheduler.ErrServerUpdating)
			},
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
	logins, err := g.ssh.Store.ListAgentLogins(ctx, account, harness)
	if err != nil {
		return nil, err
	}
	startLogin := func() (domain.LoginID, error) {
		return g.ssh.Runs.StartLogin(ctx, workspace, member, account, harness, mode, opts.Permission)
	}
	var login domain.LoginID
	if len(logins) != 0 {
		if login, err = startLogin(); err != nil {
			return nil, err
		}
	}
	asked := fallback.ModelLaunch{Model: opts.Model, Payer: func() (string, error) {
		return g.ssh.Runs.LoginPayer(ctx, workspace, member, harness, mode)
	}}
	if err = asked.Check(ctx, g.ssh.Services.Usage, member, domain.Account{Member: member, Login: login}, harness); err != nil {
		return nil, err
	}
	// Usage can take time. Read the current prompt choice and recheck any
	// selected login under the admission lock, held until the row is stored.
	if err = g.ssh.AuthorizationMu.LockContext(ctx); err != nil {
		return nil, fmt.Errorf("templates: waiting for launch admission: %w", err)
	}
	unlock := sync.OnceFunc(g.ssh.AuthorizationMu.Unlock)
	defer unlock()
	if len(logins) != 0 {
		again, loginErr := startLogin()
		if loginErr != nil {
			return nil, loginErr
		}
		if again != login {
			return nil, errors.New("templates: the selected login changed; launch again")
		}
		opts.AccountLogin = login
	}
	if err := sshd.ApplyLaunchPrompts(ctx, g.ssh.Store, member, &opts); err != nil {
		return nil, err
	}
	admitted := opts.Admitted
	opts.Admitted = func() {
		unlock()
		if admitted != nil {
			admitted()
		}
	}
	return runs.LaunchWithOptions(ctx, workspace, member, account, task, harness, mode, opts)
}
