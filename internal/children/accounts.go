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

func (s *Service) choices(ctx context.Context, p *policy) ([]protocol.ChildChoice, error) {
	account := p.owner
	if _, err := s.cfg.Authorize(ctx, s.cfg.Store, p.owner, string(account), p.workspaces()); errors.Is(err, permissions.ErrDenied) || errors.Is(err, permissions.ErrNoAccess) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	list, err := s.agentChoices(ctx, account)
	if err != nil {
		return nil, err
	}
	for i, c := range list {
		switch {
		case c.Status == choiceNotInstalled:
			continue
		case p.settings.Off.Covers(c.Harness, account):
			list[i].Status, list[i].Detail = choiceOff, offDetail(c.Harness, c.AccountName)
			continue
		}
		inherited := p.inheritedLogin(c.Harness)
		keeps, err := s.keepsLogins(ctx, account, c.Harness, inherited)
		if err != nil {
			return nil, err
		}
		start := domain.AccountOf(account)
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
		used, ok := fallback.Usage(ctx, s.cfg.Usage, start, c.Harness)
		if ok && used >= fallback.ExhaustedPercent {
			list[i].Status, list[i].Detail = choiceExhausted, fmt.Sprintf("%s's %s usage is at %.0f%%", c.AccountName, c.Harness, used)
		}
	}
	return list, nil
}

func (p *policy) inheritedLogin(harness string) domain.LoginID {
	if p.parent.Harness == harness && p.parent.AccountMember() == p.owner && p.parent.HomeMember() == p.owner {
		return cmp.Or(p.parent.AccountLogin, domain.DefaultLogin)
	}
	return ""
}

func offDetail(harness, accountName string) string {
	on := "cloudfield subsessions on --agent " + harness
	return fmt.Sprintf("%s on %s's account is off for subsessions in the owner's settings (Subsession agents in the launch panel, or %s)", harness, accountName, on)
}

// agentChoices lists every agent on account, which the caller authorized.
func (s *Service) agentChoices(ctx context.Context, account domain.MemberID) ([]protocol.ChildChoice, error) {
	if s.cfg.Agents == nil || s.cfg.Agents() == nil {
		return nil, fmt.Errorf("agent listing is unavailable")
	}
	agents, err := s.cfg.Agents().ListAgents(ctx, account, account)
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
		case a.LoginFound != nil && !*a.LoginFound:
			c.Status = choiceNotSignedIn
			c.Detail = fmt.Sprintf("%s is not signed in to %s; they sign in with cloudfield agent login %s", name, a.Name, a.Name)
		case a.LoginProblem != "":
			c.Detail = fmt.Sprintf("%s's %s login may be signed out: %s", name, a.Name, a.LoginProblem)
		}
		out = append(out, c)
	}
	return out, nil
}

// A private Codex login can only serve a child that inherits it.
func (s *Service) keepsLogins(ctx context.Context, account domain.MemberID, harness string, inherited domain.LoginID) (bool, error) {
	if harness == "codex" {
		return inherited.Added(), nil
	}
	rows, err := s.cfg.Store.ListAgentLogins(ctx, account, harness)
	return len(rows) > 0, err
}

func (s *Service) memberName(ctx context.Context, id domain.MemberID) (string, error) {
	m, err := s.cfg.Store.GetMember(ctx, id)
	if err != nil {
		return "", fmt.Errorf("read member %s: %w", id, err)
	}
	return m.DisplayName, nil
}

// launchSpec pins the login when the subsession is queued.
type launchSpec struct {
	harness string
	login   domain.LoginID
	mode    domain.LaunchMode
	model   string
}

// choose resolves a start request against the policy, refusing anything
// outside it.
func (s *Service) choose(ctx context.Context, p *policy, req protocol.ChildStartParams) (launchSpec, *protocol.Error) {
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
	if req.AccountMemberID != "" && req.AccountMemberID != string(account) {
		return launchSpec{}, denied("a subsession can use only its owner's account")
	}
	login := p.inheritedLogin(req.Harness)
	if err := s.admit(ctx, p); err != nil {
		return launchSpec{}, rpcErr(protocol.MethodChildStart, err)
	}
	if p.settings.Off.Covers(req.Harness, account) {
		name, err := s.memberName(ctx, account)
		if err != nil {
			return launchSpec{}, rpcErr(protocol.MethodChildStart, err)
		}
		return launchSpec{}, denied("%s; %s subsession options lists the agents that are on", offDetail(req.Harness, name), s.cfg.Runs.RunCLI(ctx, p.parent.ID))
	}
	choices, err := s.agentChoices(ctx, account)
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
	spec := launchSpec{harness: req.Harness, login: login, mode: mode, model: req.Model}
	defaultMode, err := s.cfg.Runs.DefaultMode(ctx, p.owner, account, spec.harness)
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
	if keeps {
		if spec.login, err = s.cfg.Runs.ChildLogin(ctx, p.parent.WorkspaceID, p.owner, account, login, req.Harness, spec.mode, p.parent.Permission); err != nil {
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
