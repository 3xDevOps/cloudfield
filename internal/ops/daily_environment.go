package ops

import (
	"context"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type environmentInput struct {
	Action   string `json:"action"`
	Agent    string `json:"agent,omitempty"`
	Enhanced bool   `json:"enhanced,omitempty"`
}

func init() {
	op := opOf("cloudfield_environment", "Change your environment", "", false, "",
		"Use this when the member asks to stop, reset or draft a recipe of their environment, or install or remove an agent.", changeEnvironment).
		enum("action", protocol.DailyEnvironmentStop, protocol.DailyEnvironmentReset, protocol.DailyEnvironmentDraftRecipe,
			protocol.DailyEnvironmentAgentInstall, protocol.DailyEnvironmentAgentRemove).
		hints(true, true).offer(TierConfirmed).behindAccess().calling(protocol.MethodDailyEnvironment)
	op.Daily = true
	Ops = append(Ops, op)
}

func changeEnvironment(ctx context.Context, c calls, in environmentInput) (string, any, error) {
	p := protocol.DailyEnvironmentParams{Action: in.Action, Agent: in.Agent, Enhanced: in.Enhanced}
	var out protocol.DailyEnvironmentResult
	if err := c.act(ctx, protocol.MethodDailyEnvironment, p, &out); err != nil {
		return "", nil, err
	}
	if out.Error != "" {
		return "", nil, fmt.Errorf("%s: %s", in.Action, out.Error)
	}
	return fmt.Sprintf("Done: %s.", in.Action), map[string]any{"write": writeDone, "result": out}, nil
}
