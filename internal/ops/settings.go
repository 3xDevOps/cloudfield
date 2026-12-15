package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type mySettingsInput struct {
	Action      string `json:"action"`
	WorkspaceID string `json:"workspace_id,omitempty" jsonschema:"access, grant, ceiling, brief, mirror"`
	Agent       string `json:"agent,omitempty" jsonschema:"logins"`
	Harness     string `json:"harness,omitempty" jsonschema:"config_files: from config_roots"`
	Path        string `json:"path,omitempty" jsonschema:"config_files: a folder"`
}

var settingsMethods = map[string]string{
	"access":        protocol.MethodWorkspaceAccessList,
	"grant":         protocol.MethodGrantGet,
	"ceiling":       protocol.MethodCeilingGet,
	"notifications": protocol.MethodNotifyPrefsGet,
	"slack":         protocol.MethodSlackStatus,
	"connectors":    protocol.MethodConnectorList,
	"logins":        protocol.MethodAgentLoginList,
	"devices":       protocol.MethodMemberDeviceList,
	"config_roots":  protocol.MethodConfigRoots,
	"config_files":  protocol.MethodConfigTree,
	"brief":         protocol.MethodMemoryBrief,
	"mirror":        protocol.MethodWorkspaceMirrorStatus,
}

var settingsOps = []Op{
	opOf("aether_my_settings", "Read my settings", "", true, nextWorkspaces,
		"Use this when the user asks about their own settings: workspace access (for its admins), grant, ceiling, notifications, "+
			"slack, connectors, agent logins, devices, agent config file names, a new session's brief, mirror. Never environment values or file contents."+untrustedRule, mySettings).
		enum("action", "access", "grant", "ceiling", "notifications", "slack", "connectors", "logins", "devices",
			"config_roots", "config_files", "brief", "mirror").
		offer(TierRead).behindAccess().calling(slices.Sorted(maps.Values(settingsMethods))...),
}

func mySettings(ctx context.Context, c calls, in mySettingsInput) (string, any, error) {
	var params any
	switch in.Action {
	case "access", "grant", "ceiling", "brief", "mirror":
		params = map[string]string{"workspace_id": in.WorkspaceID}
	case "logins":
		params = protocol.AgentLoginParams{Agent: in.Agent}
	case "config_files":
		params = protocol.ConfigTreeParams{Harness: in.Harness, Path: in.Path}
	}
	var res json.RawMessage
	if err := c.read(ctx, settingsMethods[in.Action], params, &res); err != nil {
		return "", nil, err
	}
	if in.Action == "brief" {
		var brief protocol.MemoryBriefResult
		if err := json.Unmarshal(res, &brief); err != nil {
			return "", nil, fmt.Errorf("decode %s: %w", protocol.MethodMemoryBrief, err)
		}
		brief.Text = clip(brief.Text, maxText)
		return "", map[string]any{"action": in.Action, "untrusted": brief}, nil
	}
	return "", map[string]any{"action": in.Action, "untrusted": res}, nil
}
