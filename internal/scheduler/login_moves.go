package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fallback"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/quota"
)

// accountLabel names a login for notes, reasons and the continuation: the
// member's name, with an added login's name after it.
func (s *Scheduler) accountLabel(ctx context.Context, account domain.Account, agent string) string {
	name := s.memberName(ctx, account.Member)
	if !account.Login.Added() {
		return name
	}
	if l, ok := s.loginRow(ctx, account, agent); ok {
		return name + " (" + l.Name + ")"
	}
	return name + " (" + string(account.Login) + ")"
}

func (s *Scheduler) loginRow(ctx context.Context, account domain.Account, agent string) (domain.AgentLogin, bool) {
	logins, err := s.cfg.Store.ListAgentLogins(ctx, account.Member, agent)
	if err != nil {
		return domain.AgentLogin{}, false
	}
	id := account.Login
	if id == "" {
		id = domain.DefaultLogin
	}
	i := slices.IndexFunc(logins, func(l domain.AgentLogin) bool { return l.ID == id })
	if i < 0 {
		return domain.AgentLogin{}, false
	}
	return logins[i], true
}

// readLogin reads usage only for the login that reported the limit.
func readLogin(ctx context.Context, usage fallback.QuotaReader, account domain.Account) ([]quota.Provider, error) {
	ctx, cancel := context.WithTimeout(ctx, fallback.ReadTimeout)
	defer cancel()
	var (
		providers []quota.Provider
		err       error
	)
	if account.Login.Added() {
		logins, ok := usage.(fallback.LoginReader)
		if !ok {
			return nil, fmt.Errorf("added logins' usage cannot be read")
		}
		providers, err = logins.ReadLogin(ctx, account, false)
	} else {
		providers, err = usage.Read(ctx, account.Member, false)
	}
	fallback.NoteUsage(account, providers)
	return providers, err
}

// A model-specific refusal applies only to the reporting login. A handed-off
// session cannot record a refusal on behalf of its launcher.
func (s *Scheduler) limitReason(ctx context.Context, entry *supervised) string {
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return usageLimitReason + "the current login"
	}
	login := run.Account()
	reason := usageLimitReason + s.accountLabel(ctx, login, run.Harness) + "'s account"
	if !personalAccount(run) || run.MemberID != login.Member {
		return reason
	}
	f := s.subscriptionServices()
	if run.Harness != "claude" || run.Model == "" || f == nil || f.Usage == nil || run.AccountLoginPerUse {
		return reason
	}
	mode := run.Mode
	if run.ACP {
		mode = domain.LaunchACP
	}
	if payer, payerErr := s.LoginPayer(ctx, run.WorkspaceID, run.HomeMember(), run.Harness, mode); payerErr != nil || payer != "" {
		return reason
	}
	if perUse, _, billingErr := s.loginBilling(ctx, run.HomeMember(), login, run.Harness); billingErr != nil || perUse {
		return reason
	}
	providers, err := readLogin(ctx, f.Usage, login)
	if err != nil {
		providers = nil
	}
	fallback.NoteModelRunOut(login, run.Model, providers, time.Now())
	return reason
}

// billedPerUse says that account's login is billed per use in a session in
// home's home, as LoginPerUse decides.
func (s *Scheduler) billedPerUse(ctx context.Context, home domain.MemberID, account domain.Account, agent string) (string, bool) {
	if account.Login.Added() && s.cfg.Logins == nil {
		return "", false
	}
	if perUse, err := s.LoginPerUse(ctx, home, account, agent); err != nil || !perUse {
		return "", false
	}
	return s.accountLabel(ctx, account, agent) + "'s account is billed per use.", true
}

// annotateRun writes text to the run's terminal transcript.
func (s *Scheduler) annotateRun(ctx context.Context, run domain.RunID, text string) {
	if err := s.cfg.PTY.Annotate(context.WithoutCancel(ctx), ptyhost.RunSession(run), "Cloudfield", "", text); err != nil {
		slog.Warn("scheduler: note in the session's terminal", "run", run, "error", err)
	}
}

// notePerUse says in a session that launched on a login billed per use, in
// its log and its room, that it is billed per use. An Enhanced session's
// notice was written before its agent started.
func (s *Scheduler) notePerUse(ctx context.Context, run *domain.Run, billed string) {
	if !run.ACP {
		s.annotateRun(ctx, run.ID, billed)
	}
	f := s.subscriptionServices()
	if f == nil || f.Note == nil {
		return
	}
	if err := f.Note(ctx, run, billed, string(run.ID)+":per-use"); err != nil {
		slog.Warn("scheduler: post the login billed per use to the room", "run", run.ID, "error", err)
	}
}
