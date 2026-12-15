package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Wording an agent card shows.
const (
	runsInYourEnvironment = "your environment, as you, in ~"
	signInsLiveHere       = "Your agents' sign-ins live here; this command can read them."
	rulesLaunchIt         = "These approval rules launch this definition without asking you."
)

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func (s *Server) agentInstallCard(member domain.MemberID, c *environmentChange) *protocol.Error {
	p := c.p
	prof, ok := harness.Lookup(p.Agent)
	if !ok || prof.InstallScript == "" {
		return invalidParams(fmt.Sprintf("agent %q has no install command; install it in the environment terminal", p.Agent))
	}
	if p.Enhanced && prof.EnhancedSupport() == harness.EnhancedNone {
		return invalidParams(fmt.Sprintf("agent %q has no enhanced mode", p.Agent))
	}
	info, err := s.describeAgent(member, member, prof, "shipped", prof.TUIArgs[0])
	if err != nil {
		return rpcError(fmt.Errorf("check agent %q: %w", p.Agent, err))
	}
	c.what, c.agent = "agent "+p.Agent, prof
	c.card.Target.Label = prof.Label()
	c.card.Title, c.card.Confirm = "Install "+prof.Label(), "Install"
	c.card.Lines = []protocol.DailyLine{{Label: "Runs in", Value: runsInYourEnvironment}}
	c.card.Warning = signInsLiveHere
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyCommand, Label: "Command", Text: prof.InstallCommand(p.Enhanced)}
	c.card.Facts = []protocol.DailyFact{{Name: "installed", Label: "Installed", Value: yesNo(info.Installed)}, {Name: "enhanced_installed", Label: "Enhanced installed", Value: yesNo(info.EnhancedInstalled)}}
	return nil
}

func (s *Server) agentRemoveCard(ctx context.Context, member domain.MemberID, c *environmentChange) *protocol.Error {
	p := c.p
	if p.Agent == "" {
		return invalidParams(environmentMethod + ": agent is required")
	}
	if s.cfg.Homes == nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: "persistent homes are not enabled"}
	}
	c.what = "agent " + p.Agent
	c.card.Title, c.card.Confirm = titled("Remove", p.Agent, "an agent"), "Remove"
	if prof, shipped := harness.Lookup(p.Agent); shipped && p.Agent != "custom" {
		installed, acp, err := s.agentInstalled(member, member, prof.TUIArgs[0], prof)
		if err != nil {
			return rpcError(err)
		}
		if !installed && !acp {
			return invalidParams(fmt.Sprintf("agent %q is not installed in your environment: ~/.local/bin/%s does not exist", p.Agent, prof.TUIArgs[0]))
		}
		links := []string{"~/.local/bin/" + prof.TUIArgs[0]}
		if len(prof.ACPArgs) > 0 && prof.ACPArgs[0] != prof.TUIArgs[0] {
			links = append(links, "~/.local/bin/"+prof.ACPArgs[0])
		}
		c.card.Target.Label = prof.Label()
		c.card.Lines = []protocol.DailyLine{{Label: "Removes", Value: strings.Join(links, ", ")}}
		c.card.Warning = "Its config and sign-in stay."
		c.card.Facts = []protocol.DailyFact{{Name: "installed", Label: "Installed", Value: yesNo(installed)}, {Name: "enhanced_installed", Label: "Enhanced installed", Value: yesNo(acp)}}
		return nil
	}
	row, err := s.cfg.Store.GetHarnessDefinition(ctx, member, p.Agent)
	if errors.Is(err, store.ErrNotFound) {
		return invalidParams(fmt.Sprintf("you have no agent %q; cloudfield agent list shows yours", p.Agent))
	}
	if err != nil {
		return rpcError(err)
	}
	var def harness.Definition
	if err = json.Unmarshal(row.Definition, &def); err != nil {
		return rpcError(fmt.Errorf("decode agent %q: %w", p.Agent, err))
	}
	c.card.Target.Label = p.Agent
	c.card.Lost = "Deletes your definition of " + p.Agent + "."
	c.card.Body = definitionTable(nil, &def)
	c.card.Facts = []protocol.DailyFact{{Name: "definition", Label: "Definition", Value: sha256Hex(row.Definition)}}
	return nil
}

// agentRegisterCard checks a definition as agent.register does, refuses
// one whose folders overlap where an agent or the home keeps its config or
// sign-ins, and shows every field whole, before and after, with every
// approval rule that launches it.
func (s *Server) agentRegisterCard(ctx context.Context, member domain.MemberID, c *environmentChange) *protocol.Error {
	if c.p.Definition == nil {
		return invalidParams(environmentMethod + ": agent_register takes definition")
	}
	d := *c.p.Definition
	if reservedAgentNames[d.Name] {
		return invalidParams(fmt.Sprintf("agent name %q is reserved", d.Name))
	}
	if _, shipped := harness.Lookup(d.Name); shipped {
		return invalidParams(fmt.Sprintf("agent name %q conflicts with a shipped harness", d.Name))
	}
	def := harness.Definition{Name: d.Name, TUIArgs: d.TUIArgs, HeadlessArgs: d.HeadlessArgs, ACPArgs: d.ACPArgs, ACPMode: d.ACPMode,
		Executable: d.Executable, ProfileRoot: d.ProfileRoot, CredentialPaths: expandHome(d.CredentialPaths), DenyNames: d.DenyNames}
	if err := harness.ValidateMemberDefinition(def); err != nil {
		return invalidParams(err.Error())
	}
	places, perr := s.keptPlaces(ctx, member, d.Name, true)
	if perr != nil {
		return perr
	}
	if perr = folderOverlap(places, "profile_root", def.ProfileRoot); perr != nil {
		return perr
	}
	for _, p := range def.CredentialPaths {
		if perr = folderOverlap(places, "credential_paths", p); perr != nil {
			return perr
		}
	}
	was := "none"
	var before *harness.Definition
	row, err := s.cfg.Store.GetHarnessDefinition(ctx, member, d.Name)
	switch {
	case err == nil:
		was, before = sha256Hex(row.Definition), &harness.Definition{}
		if err = json.Unmarshal(row.Definition, before); err != nil {
			return rpcError(fmt.Errorf("decode agent %q: %w", d.Name, err))
		}
	case !errors.Is(err, store.ErrNotFound):
		return rpcError(err)
	}
	rules, err := s.cfg.Store.AssistantRules(ctx, member)
	if err != nil {
		return rpcError(err)
	}
	var wording, ids []string
	for _, r := range rules {
		if r.Key.Agent == d.Name {
			wording, ids = append(wording, r.Wording), append(ids, r.ID)
		}
	}
	c.what = "agent " + d.Name
	c.card.Target.Label = d.Name
	c.card.Title, c.card.Confirm = titled("Define agent", d.Name, "an agent"), "Save agent"
	c.card.Body = definitionTable(before, &def)
	c.card.Facts = []protocol.DailyFact{{Name: "definition", Label: "Your definition now", Value: was}, {Name: "rules", Label: "Approval rules naming it", Value: cmp.Or(strings.Join(ids, " "), "none")}}
	if len(wording) > 0 {
		c.card.Lines = []protocol.DailyLine{{Label: "Approval rules", Value: strings.Join(wording, "\n")}}
		c.card.Warning = rulesLaunchIt
	}
	return nil
}

// definitionTable shows every field of after whole, beside before's when
// it replaces one.
func definitionTable(before, after *harness.Definition) *protocol.DailyBody {
	list := func(v []string) string {
		if len(v) == 0 {
			return ""
		}
		raw, _ := json.Marshal(v)
		return string(raw)
	}
	fields := func(d *harness.Definition) []string {
		if d == nil {
			return make([]string, 9)
		}
		return []string{d.Name, d.Executable, list(d.TUIArgs), list(d.HeadlessArgs), list(d.ACPArgs), d.ACPMode, d.ProfileRoot, list(d.CredentialPaths), list(d.DenyNames)}
	}
	names := []string{"name", "executable", "tui_args", "headless_args", "acp_args", "acp_mode", "profile_root", "credential_paths", "deny_names"}
	now, next := fields(before), fields(after)
	rows := [][]string{{"Field", "Value"}}
	if before != nil {
		rows[0] = []string{"Field", "Now", "After"}
	}
	for i, name := range names {
		if before != nil {
			rows = append(rows, []string{name, now[i], next[i]})
		} else {
			rows = append(rows, []string{name, next[i]})
		}
	}
	return &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Definition", Rows: rows}
}

// folderOverlap refuses a definition's folder p, a path in the container,
// that is inside or holds a place in places.
func folderOverlap(places []keptPlace, field, p string) *protocol.Error {
	if p == "" {
		return nil
	}
	rel := harness.HomeRelative(p)
	if path.IsAbs(rel) {
		return nil
	}
	for _, kept := range places {
		if atOrBelow(rel, kept.rel) || atOrBelow(kept.rel, rel) {
			return invalidParams(fmt.Sprintf("%s overlaps where %s keeps its config or sign-in. Choose another folder.", field, kept.who))
		}
	}
	return nil
}

func (s *Server) runAgentChange(ctx context.Context, member domain.MemberID, c environmentChange) (any, *protocol.Error) {
	p := c.p
	switch p.Action {
	case protocol.DailyEnvironmentAgentInstall:
		raw, _ := json.Marshal(protocol.AgentInstallParams{Name: p.Agent, Enhanced: p.Enhanced})
		out, perr := s.agentInstall(ctx, member, raw)
		if perr != nil {
			return nil, perr
		}
		r := out.(protocol.AgentInstallResult)
		return protocol.DailyEnvironmentResult{Installed: &r.Installed, EnhancedInstalled: &r.EnhancedInstalled, Error: r.Error}, nil
	case protocol.DailyEnvironmentAgentRemove:
		raw, _ := json.Marshal(protocol.AgentRemoveParams{Name: p.Agent})
		out, perr := s.agentRemove(ctx, member, raw)
		if perr != nil {
			return nil, perr
		}
		return protocol.DailyEnvironmentResult{Removed: out.(protocol.AgentRemoveResult).Removed}, nil
	}
	raw, _ := json.Marshal(protocol.AgentRegisterParams{Definition: *p.Definition})
	if _, perr := s.agentRegister(ctx, member, raw); perr != nil {
		return nil, perr
	}
	return protocol.DailyEnvironmentResult{}, nil
}
