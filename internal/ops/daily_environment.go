package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type environmentInput struct {
	Action     string            `json:"action"`
	Agent      string            `json:"agent,omitempty"`
	Path       string            `json:"path,omitempty"`
	Edits      []checkoutEdit    `json:"edits,omitempty"`
	Content    *string           `json:"content,omitempty"`
	Files      []environmentFile `json:"files,omitempty"`
	SnapshotID string            `json:"snapshot_id,omitempty"`
	Enhanced   bool              `json:"enhanced,omitempty"`
	Definition map[string]any    `json:"definition,omitempty" jsonschema:"agent_register: fields in aether_docs assistant-actions"`
}

type environmentFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func init() {
	op := opOf("aether_environment", "Change your environment", "", false, "",
		"Use this when the member asks to stop, reset or draft a recipe of their environment, edit (each old found once), push or roll back an agent's config, or install, remove or define an agent.", changeEnvironment).
		enum("action", protocol.DailyEnvironmentStop, protocol.DailyEnvironmentReset, protocol.DailyEnvironmentDraftRecipe, protocol.DailyEnvironmentConfigWrite,
			protocol.DailyEnvironmentProfilePush, protocol.DailyEnvironmentProfileRollback, protocol.DailyEnvironmentAgentInstall,
			protocol.DailyEnvironmentAgentRemove, protocol.DailyEnvironmentAgentRegister).
		hints(true, true).offer(TierConfirmed).behindAccess().calling(protocol.MethodDailyEnvironment)
	op.Daily = true
	Ops = append(Ops, op)
}

func changeEnvironment(ctx context.Context, c calls, in environmentInput) (string, any, error) {
	p := protocol.DailyEnvironmentParams{Action: in.Action, Agent: in.Agent, Path: in.Path, Content: in.Content, SnapshotID: in.SnapshotID, Enhanced: in.Enhanced}
	if in.Definition != nil {
		raw, err := json.Marshal(in.Definition)
		if err != nil {
			return "", nil, invalid("definition: %v", err)
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err = dec.Decode(&p.Definition); err != nil {
			return "", nil, invalid("definition: %v", err)
		}
	}
	for _, e := range in.Edits {
		p.Edits = append(p.Edits, protocol.DailyEdit(e))
	}
	for _, f := range in.Files {
		p.Files = append(p.Files, protocol.DailyEnvironmentFile(f))
	}
	var out protocol.DailyEnvironmentResult
	if err := c.act(ctx, protocol.MethodDailyEnvironment, p, &out); err != nil {
		return "", nil, err
	}
	if out.Error != "" {
		return "", nil, fmt.Errorf("%s: %s", in.Action, out.Error)
	}
	return fmt.Sprintf("Done: %s.", in.Action), map[string]any{"write": writeDone, "result": out}, nil
}
