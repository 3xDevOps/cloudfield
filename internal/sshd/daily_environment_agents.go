package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Wording an agent card shows.
const (
	runsInYourEnvironment = "your environment, as you, in ~"
	signInsLiveHere       = "Your agents' sign-ins live here; this command can read them."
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
	installed, acp, err := s.agentInstalled(member, member, prof.TUIArgs[0], prof)
	if err != nil {
		return rpcError(fmt.Errorf("check agent %q: %w", p.Agent, err))
	}
	c.what, c.agent = "agent "+p.Agent, prof
	c.card.Target.Label = prof.Label()
	c.card.Title, c.card.Confirm = "Install "+prof.Label(), "Install"
	c.card.Lines = []protocol.DailyLine{{Label: "Runs in", Value: runsInYourEnvironment}}
	c.card.Warning = signInsLiveHere
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyCommand, Label: "Command", Text: prof.InstallCommand(p.Enhanced)}
	c.card.Facts = []protocol.DailyFact{{Name: "installed", Label: "Installed", Value: yesNo(installed)}, {Name: "enhanced_installed", Label: "Enhanced installed", Value: yesNo(acp)}}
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
		bins := []string{".local/bin/" + prof.TUIArgs[0]}
		if len(prof.ACPArgs) > 0 && prof.ACPArgs[0] != prof.TUIArgs[0] {
			bins = append(bins, ".local/bin/"+prof.ACPArgs[0])
		}
		if perr := s.signInPaths(ctx, member, bins...); perr != nil {
			return perr
		}
		installed, acp, err := s.agentInstalled(member, member, prof.TUIArgs[0], prof)
		if err != nil {
			return rpcError(err)
		}
		if !installed && !acp {
			return invalidParams(fmt.Sprintf("agent %q is not installed in your environment: ~/.local/bin/%s does not exist", p.Agent, prof.TUIArgs[0]))
		}
		links := make([]string, len(bins))
		for i, b := range bins {
			links[i] = "~/" + b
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
	c.card.Body = definitionTable(&def)
	c.card.Facts = []protocol.DailyFact{{Name: "definition", Label: "Definition", Value: sha256Hex(row.Definition)}}
	return nil
}

// definitionTable shows every field of def whole.
func definitionTable(def *harness.Definition) *protocol.DailyBody {
	list := func(v []string) string {
		if len(v) == 0 {
			return ""
		}
		raw, _ := json.Marshal(v)
		return string(raw)
	}
	names := []string{"name", "executable", "tui_args", "headless_args", "acp_args", "acp_mode", "profile_root", "credential_paths", "deny_names"}
	values := []string{def.Name, def.Executable, list(def.TUIArgs), list(def.HeadlessArgs), list(def.ACPArgs), def.ACPMode, def.ProfileRoot, list(def.CredentialPaths), list(def.DenyNames)}
	rows := [][]string{{"Field", "Value"}}
	for i, name := range names {
		rows = append(rows, []string{name, values[i]})
	}
	return &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Definition", Rows: rows}
}

func (s *Server) runAgentChange(ctx context.Context, member domain.MemberID, c environmentChange) (any, *protocol.Error) {
	p := c.p
	if p.Action == protocol.DailyEnvironmentAgentRemove {
		raw, _ := json.Marshal(protocol.AgentRemoveParams{Name: p.Agent})
		out, perr := s.agentRemove(ctx, member, raw)
		if perr != nil {
			return nil, perr
		}
		return protocol.DailyEnvironmentResult{Removed: out.(protocol.AgentRemoveResult).Removed}, nil
	}
	var result protocol.DailyEnvironmentResult
	if _, code, err := s.cfg.Runs.InstallAgent(ctx, member, c.agent.InstallCommand(p.Enhanced)); errors.Is(err, scheduler.ErrAgentInstallRunning) {
		return nil, rpcError(err)
	} else if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: environmentMethod + ": the install did not finish. Run it in the environment terminal to see its output."}
	} else if code != 0 {
		result.Error = fmt.Sprintf("the install command exited %d", code)
	}
	installed, acp, err := s.agentInstalled(member, member, c.agent.TUIArgs[0], c.agent)
	if err != nil {
		return nil, rpcError(fmt.Errorf("check agent %q: %w", p.Agent, err))
	}
	result.Installed, result.EnhancedInstalled = &installed, &acp
	return result, nil
}
