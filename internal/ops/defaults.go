package ops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const (
	savedApply  = "apply"
	savedIgnore = "ignore"
)

// defaultSkip is a saved launch choice a launch did not use, by the input
// field it would have filled, and why.
type defaultSkip = protocol.AssistantDefaultSkip

// savedFill is what the member's saved launch choices filled into a
// launch: the input fields, and the choices it skipped.
type savedFill struct {
	Applied   []string
	Skipped   []defaultSkip
	Unchecked []defaultSkip
}

func (f *savedFill) apply(field string) { f.Applied = append(f.Applied, field) }

func (f *savedFill) skip(field, reason string) {
	f.Skipped = append(f.Skipped, defaultSkip{Field: field, Reason: reason})
}

// unchecked notes field as applied without a check when the agents could
// not be listed; the server checks it at launch.
func (f *savedFill) unchecked(field string, listErr error) {
	if listErr != nil {
		f.Unchecked = append(f.Unchecked, defaultSkip{Field: field, Reason: "could not list the agents to check it, so the server checks it at launch: " + listErr.Error()})
	}
}

func (f savedFill) stamp(r *launchReceipt) {
	r.DefaultsApplied, r.DefaultsSkipped, r.DefaultsUnchecked = f.Applied, f.Skipped, f.Unchecked
}

// savedDefaults reads the caller's saved launch choices for a launch that
// applies them; one that ignores them gets none.
func savedDefaults(ctx context.Context, read Call, use string) (protocol.LaunchDefaultsResult, error) {
	var res protocol.LaunchDefaultsResult
	switch use {
	case "", savedApply:
	case savedIgnore:
		return res, nil
	default:
		return res, invalid("saved_defaults %q is not apply or ignore", use)
	}
	if err := read(ctx, protocol.MethodLaunchDefaultsGet, nil, &res); err != nil {
		return res, fmt.Errorf("read your saved launch defaults (pass saved_defaults ignore to launch without them): %w", err)
	}
	return res, nil
}

// savedIssue is why one of issues, launch.defaults.get's invalid or unknown
// list, names the saved field's value.
func savedIssue(issues []protocol.LaunchDefaultIssue, field, value string) (string, bool) {
	i := slices.IndexFunc(issues, func(is protocol.LaunchDefaultIssue) bool { return is.Field == field && is.Value == value })
	if i < 0 {
		return "", false
	}
	return issues[i].Reason, true
}

type agentLister func() ([]protocol.AgentInfo, error)

func listAgents(ctx context.Context, read Call) agentLister {
	return sync.OnceValues(func() ([]protocol.AgentInfo, error) {
		var res protocol.AgentListResult
		err := read(ctx, protocol.MethodAgentList, protocol.AgentListParams{}, &res)
		return res.Agents, err
	})
}

// launchSlots are the fields of a launch's input the saved choices may
// fill.
type launchSlots struct {
	harness, mode, model, permission *string
}

// fillSaved skips unavailable agents and modes, but lets the agent check an unknown model.
func fillSaved(saved protocol.LaunchDefaultsResult, slots launchSlots, agentsOn agentLister) (savedFill, error) {
	var fill savedFill
	d := saved.Defaults
	if *slots.permission == "" && d.Permission != "" {
		*slots.permission = d.Permission
		fill.apply("permission")
	}
	if *slots.harness == "" && d.Agent != "" {
		reason, err := agentRefused(d.Agent, agentsOn)
		if reason != "" {
			fill.skip("harness", reason)
		} else {
			*slots.harness = d.Agent
			fill.apply("harness")
			fill.unchecked("harness", err)
		}
	}
	if *slots.harness == "" {
		why := "you have no saved agent"
		if i := slices.IndexFunc(fill.Skipped, func(s defaultSkip) bool { return s.Field == "harness" }); i >= 0 {
			why = fmt.Sprintf("your saved agent %s cannot launch: %s", d.Agent, fill.Skipped[i].Reason)
		}
		return fill, invalid("harness is required: %s; cloudfield_launch_options lists the agents", why)
	}
	choice, ok := d.Agents[*slots.harness]
	if !ok {
		return fill, nil
	}
	if *slots.mode == "" && choice.Mode != "" {
		reason, err := modeRefused(*slots.harness, choice.Mode, agentsOn)
		if reason != "" {
			fill.skip("mode", reason)
		} else {
			*slots.mode = choice.Mode
			fill.apply("mode")
			fill.unchecked("mode", err)
		}
	}
	if *slots.model == "" && choice.Model != "" {
		*slots.model = choice.Model
		fill.apply("model")
		if reason, unknown := savedIssue(saved.Unknown, "agents."+*slots.harness+".model", choice.Model); unknown {
			fill.Unchecked = append(fill.Unchecked, defaultSkip{Field: "model", Reason: reason})
		}
	}
	return fill, nil
}

// agentOn is harness as listed on account, or why it cannot be read.
// A failed agent list is listErr, not a refusal: agent.list fails whole
// when any one agent cannot be read, and run.launch checks the one asked
// for.
func agentOn(harness string, agentsOn agentLister) (info protocol.AgentInfo, refusal string, listErr error) {
	agents, err := agentsOn()
	if err != nil {
		return protocol.AgentInfo{}, "", err
	}
	i := slices.IndexFunc(agents, func(info protocol.AgentInfo) bool { return info.Name == harness })
	if i < 0 {
		return protocol.AgentInfo{}, fmt.Sprintf("no agent named %q is available on this account", harness), nil
	}
	return agents[i], "", nil
}

// agentRefused is why harness cannot launch on account, as
// cloudfield_launch_options says, or "".
func agentRefused(harness string, agentsOn agentLister) (string, error) {
	info, reason, err := agentOn(harness, agentsOn)
	if reason != "" || err != nil {
		return reason, err
	}
	return rowOfAgent(info).Refused, nil
}

// modeRefused is why harness cannot start in mode on account, as
// cloudfield_launch_options lists its modes, or "".
func modeRefused(harness, mode string, agentsOn agentLister) (string, error) {
	info, reason, err := agentOn(harness, agentsOn)
	if reason != "" || err != nil {
		return reason, err
	}
	row := rowOfAgent(info)
	allowed := row.Modes
	if slices.Contains(allowed, mode) {
		return "", nil
	}
	names := make([]string, len(allowed))
	for j, m := range allowed {
		names[j] = modeNames[m]
	}
	return fmt.Sprintf("%s cannot start in %s mode on this account; it offers %s", harness, cmp.Or(modeNames[mode], mode), cmp.Or(strings.Join(names, ", "), "none")), nil
}

// savedConflict adds to a keyed retry's refusal that the saved choices it
// was filled from may have changed since the key's first launch. It applies
// whenever the launch reads saved choices, even when they fill nothing now:
// the first attempt may have used choices since cleared.
func savedConflict(err error, applies, keyed bool) error {
	var perr *protocol.Error
	if !keyed || !applies || !errors.As(err, &perr) || perr.Code != protocol.CodeConflict {
		return err
	}
	return &protocol.Error{Code: perr.Code, Data: perr.Data,
		Message: perr.Message + "; your saved defaults may have changed since the first attempt; pass the fields explicitly"}
}
