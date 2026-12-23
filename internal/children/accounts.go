package children

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/fallback"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const (
	choiceReady        = "ready"
	choiceExhausted    = "exhausted"
	choiceNotInstalled = "not-installed"
	choiceNotSignedIn  = "not-signed-in"
	choiceOff          = "off"
)

var modeNames = map[string]domain.LaunchMode{
	"standard": domain.LaunchTUI, "enhanced": domain.LaunchACP, "background": domain.LaunchHeadless,
	"tui": domain.LaunchTUI, "acp": domain.LaunchACP, "headless": domain.LaunchHeadless,
}

func modeName(m domain.LaunchMode) string {
	switch m {
	case domain.LaunchACP:
		return "enhanced"
	case domain.LaunchHeadless:
		return "background"
	}
	return "standard"
}

// choices lists what the policy lets a child run, each with its state: every
// agent on the owner's own account and on each account shared with the owner
// whose owner reaches the parent's workspaces.
func (s *Service) choices(ctx context.Context, p *policy) ([]protocol.ChildChoice, error) {
	accounts, err := s.sharedAccounts(ctx, p.owner)
	if err != nil {
		return nil, err
	}
	var out []protocol.ChildChoice
	for _, account := range accounts {
		if _, err := s.cfg.Authorize(ctx, s.cfg.Store, p.owner, string(account), p.workspaces()); errors.Is(err, permissions.ErrDenied) || errors.Is(err, permissions.ErrNoAccess) {
			continue
		} else if err != nil {
			return nil, err
		}
		list, err := s.agentChoices(ctx, p.owner, account)
		if err != nil {
			return nil, err
		}
		for i, c := range list {
			switch {
			case c.Harness == "codex" && p.parent.Harness == "codex" && p.parent.AccountLogin.Added() && account != p.owner:
				list[i].Status, list[i].Detail = choiceOff, "a Codex subsession must keep its parent's named login"
				continue
			case c.Status == choiceNotInstalled:
				continue
			case p.settings.Off.Covers(c.Harness, account):
				list[i].Status, list[i].Detail = choiceOff, offDetail(p.settings.Off, c.Harness, account, c.AccountName)
				continue
			}
			var inherited domain.LoginID
			if (c.Harness != "claude" || p.parent.Fallback.Disabled) && account == p.parent.AccountMember() && c.Harness == p.parent.Harness && p.parent.HomeMember() == p.owner {
				inherited = cmp.Or(p.parent.AccountLogin, domain.DefaultLogin)
			}
			keeps, err := s.keepsLogins(ctx, account, c.Harness, inherited)
			if err != nil {
				return nil, err
			}
			start := domain.AccountOf(account)
			// The listing reads the account's default login's files. Where the
			// account's owner keeps logins, a subsession is judged as dispatch
			// judges it: by the login it starts from, which signs in, and the
			// login a spent one gives way to.
			if keeps {
				login, loginErr := s.cfg.Runs.ChildLogin(ctx, p.parent.WorkspaceID, p.owner, account, inherited, c.Harness, p.parent.Mode, p.parent.Permission)
				if loginErr != nil {
					list[i].Status, list[i].Detail = choiceNotSignedIn, loginErr.Error()
					continue
				}
				list[i].Status, list[i].Detail, start.Login = choiceReady, "", login
			}
			if list[i].Status != choiceReady {
				continue
			}
			used, ok := s.usedPercent(ctx, p.owner, start, c.Harness)
			if keeps {
				used, ok = s.dispatchUsed(ctx, p, start, c.Harness, p.parent.Mode)
			}
			if ok && used >= fallback.ExhaustedPercent {
				list[i].Status, list[i].Detail = choiceExhausted, fmt.Sprintf("%s's %s usage is at %.0f%%", c.AccountName, c.Harness, used)
				// Exhausted, dispatch stays on the login it starts from.
				login, err := fallback.LoginSettings(ctx, s.cfg.Store, start, c.Harness)
				if err != nil {
					return nil, err
				}
				if login.UsageLimit < domain.NoUsageLimit {
					list[i].Detail = fmt.Sprintf("%s's %s usage is at its %d%% usage limit", c.AccountName, c.Harness, login.UsageLimit)
				}
			}
		}
		out = append(out, list...)
	}
	return out, nil
}

func (s *Service) sharedAccounts(ctx context.Context, member domain.MemberID) ([]domain.MemberID, error) {
	sharers, err := s.cfg.Store.ListAccountOwners(ctx, member)
	if err != nil {
		return nil, err
	}
	accounts := []domain.MemberID{member}
	for _, m := range sharers {
		accounts = append(accounts, m.ID)
	}
	return accounts, nil
}

// offDetail names the command that turns harness back on for account: the
// agent's own entry when it is off everywhere, else the account's.
func offDetail(off domain.ChildChoicesOff, harness string, account domain.MemberID, accountName string) string {
	on := "cloudfield subsessions on --agent " + harness
	if !off.Covers(harness, "") {
		on += " --account " + string(account)
	}
	return fmt.Sprintf("%s on %s's account is off for subsessions in the owner's settings (Subsession agents in the launch panel, or %s)", harness, accountName, on)
}

// agentChoices lists every agent on account, which the caller authorized.
func (s *Service) agentChoices(ctx context.Context, owner, account domain.MemberID) ([]protocol.ChildChoice, error) {
	if s.cfg.Agents == nil || s.cfg.Agents() == nil {
		return nil, fmt.Errorf("agent listing is unavailable")
	}
	agents, err := s.cfg.Agents().ListAgents(ctx, owner, account)
	if err != nil {
		return nil, err
	}
	name, err := s.memberName(ctx, account)
	if err != nil {
		return nil, err
	}
	out := make([]protocol.ChildChoice, 0, len(agents))
	for _, a := range agents {
		c := protocol.ChildChoice{AccountMemberID: string(account), AccountName: name, Harness: a.Name, DisplayName: a.DisplayName, Status: choiceReady}
		c.Modes = []string{"standard", "background"}
		c.DefaultMode = "standard"
		if s.cfg.Runs.WakeRefusal(a.Name, domain.LaunchTUI) != nil {
			c.Modes, c.DefaultMode = []string{"background"}, "background"
		}
		if a.EnhancedInstalled {
			c.Modes = append([]string{"enhanced"}, c.Modes...)
			c.DefaultMode = "enhanced"
		}
		switch {
		case !a.Installed:
			c.Status = choiceNotInstalled
			c.Detail = fmt.Sprintf("%s is not installed in %s's environment; they run cloudfield agent add %s", a.Name, name, a.Name)
		case a.OwnAccountOnly:
			c.Status = choiceNotInstalled
			c.Detail = fmt.Sprintf("%s is your own agent definition, which runs only on your own account", a.Name)
		case a.Unavailable != "":
			c.Status = choiceNotSignedIn
			c.Detail = a.Unavailable
		case a.LoginMissing || (a.LoginFound != nil && !*a.LoginFound):
			c.Status = choiceNotSignedIn
			c.Detail = fmt.Sprintf("%s is not signed in to %s; they sign in with cloudfield agent login %s", name, a.Name, a.Name)
		case a.LoginProblem != "":
			c.Detail = fmt.Sprintf("%s's %s login may be signed out: %s", name, a.Name, a.LoginProblem)
		}
		out = append(out, c)
	}
	return out, nil
}

// usedPercent is login's quota use for harness, when readable.
func (s *Service) usedPercent(ctx context.Context, owner domain.MemberID, login domain.Account, harness string) (float64, bool) {
	measured, err := fallback.Measure(ctx, s.cfg.Store, s.cfg.Usage, owner, login, harness, domain.AccountFallback{})
	if err != nil {
		return 0, false
	}
	used, ok := measured[login]
	return used, ok
}

// A private Codex login can only serve a child that inherits it.
func (s *Service) keepsLogins(ctx context.Context, account domain.MemberID, harness string, inherited domain.LoginID) (bool, error) {
	if harness == "codex" {
		return inherited.Added(), nil
	}
	rows, err := s.cfg.Store.ListAgentLogins(ctx, account, harness)
	return len(rows) > 0, err
}

// dispatchUsed is the quota use, when readable, of the login dispatch runs
// a subsession of p's owner on when it starts from start: start, or another
// login of its account that start gives way to.
func (s *Service) dispatchUsed(ctx context.Context, p *policy, start domain.Account, harness string, mode domain.LaunchMode) (float64, bool) {
	unknown, err := s.cfg.Runs.LoginUsageUnknown(ctx, p.owner, start, harness)
	if err != nil {
		return 0, false
	}
	payer, err := s.cfg.Runs.LoginPayer(ctx, p.parent.WorkspaceID, p.owner, harness, mode)
	if err != nil {
		return 0, false
	}
	policy := domain.AccountFallback{Disabled: p.parent.Fallback.Disabled, Order: []domain.MemberID{start.Member}}
	measured, err := fallback.MeasureStart(ctx, s.cfg.Store, s.cfg.Usage, p.owner, start, harness, policy, unknown && payer == "")
	if err != nil {
		return 0, false
	}
	chosen, _ := fallback.Select(ctx, s.cfg.Store, measured, p.owner, start, harness, p.workspaces(), policy, func(ctx context.Context, login domain.Account) (bool, error) {
		if payer != "" && login.Login.Added() {
			return false, nil
		}
		return s.cfg.Runs.FallbackLaunchable(ctx, p.owner, start.Member, login, harness, mode, p.parent.Permission)
	})
	used, ok := measured[chosen]
	return used, ok
}

func (s *Service) memberName(ctx context.Context, id domain.MemberID) (string, error) {
	m, err := s.cfg.Store.GetMember(ctx, id)
	if err != nil {
		return "", fmt.Errorf("read member %s: %w", id, err)
	}
	return m.DisplayName, nil
}

// launchSpec is the agent, account, mode, model and fallback a child runs.
type launchSpec struct {
	harness  string
	account  domain.MemberID
	login    domain.LoginID
	mode     domain.LaunchMode
	model    string
	fallback domain.AccountFallback
}

// choose resolves a start request against the policy, refusing anything
// outside it.
func (s *Service) choose(ctx context.Context, p *policy, req protocol.ChildStartParams) (launchSpec, *protocol.Error) {
	spec, refusal := s.chooseOnAccount(ctx, p, req)
	if refusal == nil || refusal.Code != protocol.CodeDenied || req.Harness != "claude" || req.AccountMemberID != "" || p.parent.Fallback.Disabled {
		return spec, refusal
	}
	// Usage fallback needs an eligible account to start from. The owner
	// may have no installation, sign-in or enabled login of their own.
	order := p.parent.Fallback.Order
	if len(order) == 0 {
		var err error
		order, err = s.sharedAccounts(ctx, p.owner)
		if err != nil {
			return launchSpec{}, rpcErr(protocol.MethodChildStart, err)
		}
	}
	for _, member := range order {
		if member == p.owner || member == "" {
			continue
		}
		req.AccountMemberID = string(member)
		if shared, err := s.chooseOnAccount(ctx, p, req); err == nil {
			return shared, nil
		}
	}
	return launchSpec{}, refusal
}

func (s *Service) chooseOnAccount(ctx context.Context, p *policy, req protocol.ChildStartParams) (launchSpec, *protocol.Error) {
	var mode domain.LaunchMode
	if req.Mode != "" {
		var ok bool
		if mode, ok = modeNames[req.Mode]; !ok {
			return launchSpec{}, invalid("mode must be standard, enhanced or background")
		}
	}
	if err := domain.ValidModel(req.Model); err != nil {
		return launchSpec{}, invalid("%s", err.Error())
	}
	account := p.owner
	var login domain.LoginID
	switch {
	case req.Harness == "codex" && p.parent.Harness == "codex" && p.parent.AccountLogin.Added():
		if req.AccountMemberID != "" && req.AccountMemberID != string(p.owner) || p.parent.AccountMember() != p.owner {
			return launchSpec{}, denied("a Codex subsession must keep its parent's named login")
		}
		login = p.parent.AccountLogin
	case req.AccountMemberID != "":
		account = domain.MemberID(req.AccountMemberID)
	case (req.Harness != "claude" || p.parent.Fallback.Disabled) && req.Harness == p.parent.Harness && p.parent.HomeMember() == p.owner:
		account, login = p.parent.AccountMember(), cmp.Or(p.parent.AccountLogin, domain.DefaultLogin)
	}
	if err := s.admit(ctx, p, account); err != nil {
		return launchSpec{}, rpcErr(protocol.MethodChildStart, err)
	}
	if p.settings.Off.Covers(req.Harness, account) {
		name, err := s.memberName(ctx, account)
		if err != nil {
			return launchSpec{}, rpcErr(protocol.MethodChildStart, err)
		}
		return launchSpec{}, denied("%s; %s subsession options lists the agents and accounts that are on", offDetail(p.settings.Off, req.Harness, account, name), s.cfg.Runs.RunCLI(ctx, p.parent.ID))
	}
	choices, err := s.agentChoices(ctx, p.owner, account)
	if err != nil {
		return launchSpec{}, rpcErr(protocol.MethodChildStart, err)
	}
	keeps, err := s.keepsLogins(ctx, account, req.Harness, login)
	if err != nil {
		return launchSpec{}, rpcErr(protocol.MethodChildStart, err)
	}
	for _, c := range choices {
		if c.Harness != req.Harness || (c.Status != choiceNotInstalled && c.Status != choiceNotSignedIn) || (keeps && c.Status == choiceNotSignedIn) {
			continue
		}
		return launchSpec{}, denied("%s", c.Detail)
	}
	spec := launchSpec{harness: req.Harness, account: account, login: login, mode: mode, model: req.Model, fallback: p.parent.Fallback}
	if spec.harness == "codex" && spec.login.Added() {
		spec.fallback = domain.AccountFallback{Disabled: true}
	}
	defaultMode, err := s.cfg.Runs.DefaultMode(ctx, p.owner, spec.account, spec.harness)
	if err != nil {
		return launchSpec{}, invalid("agent %q: %s; %s subsession options lists the agents", req.Harness, err.Error(), s.cfg.Runs.RunCLI(ctx, p.parent.ID))
	}
	if spec.mode == "" {
		spec.mode = defaultMode
		if s.cfg.Runs.WakeRefusal(spec.harness, spec.mode) != nil {
			spec.mode = domain.LaunchHeadless
		}
	} else if refusal := s.cfg.Runs.WakeRefusal(spec.harness, spec.mode); refusal != nil {
		return launchSpec{}, denied("%s", refusal.Error())
	}
	// Where the account's owner keeps logins, the default login's files
	// decide nothing: a subsession is refused only when no login serves it.
	if keeps {
		if _, err := s.cfg.Runs.ChildLogin(ctx, p.parent.WorkspaceID, p.owner, account, login, req.Harness, spec.mode, p.parent.Permission); err != nil {
			return launchSpec{}, denied("%s", err.Error())
		}
	}
	return spec, nil
}

func trimPurpose(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80])
	}
	return s
}
