package events

// TypeWorkspaceIconChanged reports a workspace's icon after it changed. It
// is published in that workspace.
const TypeWorkspaceIconChanged Type = "workspace.icon.changed"

// WorkspaceIconChangedPayload carries the icon's version, absent when the
// workspace has none.
type WorkspaceIconChangedPayload struct {
	Icon string `json:"icon,omitempty"`
}

func (WorkspaceIconChangedPayload) EventType() Type { return TypeWorkspaceIconChanged }

func init() { registerPayload[WorkspaceIconChangedPayload](TypeWorkspaceIconChanged) }
