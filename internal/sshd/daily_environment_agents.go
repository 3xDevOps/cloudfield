package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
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

// agentLinks are the home paths of prof's links in ~/.local/bin.
func agentLinks(prof harness.Profile) []string {
	bins := []string{".local/bin/" + prof.TUIArgs[0]}
	if len(prof.ACPArgs) > 0 && prof.ACPArgs[0] != prof.TUIArgs[0] {
		bins = append(bins, ".local/bin/"+prof.ACPArgs[0])
	}
	return bins
}

// agentRoots are the home paths an install or removal of prof writes: its
// links, its install folders and the npm package trees it and its
// Enhanced adapter install into.
func agentRoots(prof harness.Profile) []string {
	roots := slices.Concat(agentLinks(prof), prof.InstallPaths)
	if prof.NPMPackage != "" {
		roots = append(roots, ".local/lib/node_modules/"+prof.NPMPackage)
	}
	if prof.ACPInstall != nil {
		roots = append(roots, ".local/lib/node_modules/"+prof.ACPInstall.Package)
	}
	return roots
}

func (s *Server) agentInstallCard(ctx context.Context, member domain.MemberID, c *environmentChange) *protocol.Error {
	p := c.p
	prof, ok := harness.Lookup(p.Agent)
	if !ok || prof.InstallScript == "" {
		return invalidParams(fmt.Sprintf("agent %q has no install command; install it in the environment terminal", p.Agent))
	}
	if p.Enhanced && prof.EnhancedSupport() == harness.EnhancedNone {
		return invalidParams(fmt.Sprintf("agent %q has no enhanced mode", p.Agent))
	}
	if perr := s.signInPaths(ctx, member, agentRoots(prof)...); perr != nil {
		return perr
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
	prof, shipped := harness.Lookup(p.Agent)
	if !shipped || p.Agent == "custom" {
		return personOnly()
	}
	if s.cfg.Homes == nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: "persistent homes are not enabled"}
	}
	bins := agentLinks(prof)
	if perr := s.signInPaths(ctx, member, agentRoots(prof)...); perr != nil {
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
	c.what = "agent " + p.Agent
	c.card.Title, c.card.Confirm = titled("Remove", p.Agent, "an agent"), "Remove"
	c.card.Target.Label = prof.Label()
	c.card.Lines = []protocol.DailyLine{{Label: "Removes", Value: strings.Join(links, ", ")}}
	c.card.Warning = "Its config and sign-in stay."
	c.card.Facts = []protocol.DailyFact{{Name: "installed", Label: "Installed", Value: yesNo(installed)}, {Name: "enhanced_installed", Label: "Enhanced installed", Value: yesNo(acp)}}
	return nil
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
	if _, code, err := s.cfg.Runs.InstallAgent(ctx, member, c.agent, c.agent.InstallCommand(p.Enhanced)); errors.Is(err, scheduler.ErrAgentInstallRunning) {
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
