package protocol

import "time"

// Level and scope methods. assistant.level.set writes only the caller's
// level; delegate.scope.pause and delegate.scope.resume are for a
// workspace's admins, or with server true for a super admin. The Assistant
// may call only assistant.level.get; a connector may call none of them.
const (
	MethodAssistantLevelGet   = "assistant.level.get"
	MethodAssistantLevelSet   = "assistant.level.set"
	MethodDelegateScopePause  = "delegate.scope.pause"
	MethodDelegateScopeResume = "delegate.scope.resume"
)

// AssistantLevelSetParams saves the caller's level. BaseVersion is the
// level's version the caller read, 0 when it had none; either is refused
// once the level has moved on, with the saved AssistantLevel as the
// conflict's data.
type AssistantLevelSetParams struct {
	Level       string `json:"level"`
	BaseVersion int    `json:"base_version"`
}

// AssistantLevelGetParams pages the level's changes: Before is the cursor a
// previous result returned.
type AssistantLevelGetParams struct {
	Before string `json:"before,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// AssistantLevel is the level a member saved and the steps they accepted.
type AssistantLevel struct {
	Level     string    `json:"level"`
	Accept    []int     `json:"accept"`
	Version   int       `json:"version"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AssistantLevelWorkspace is the level in one workspace the member reaches.
// Effective is the level that holds there, "paused" while a Pause holds,
// "capabilities" when the grant there was set by capabilities, and empty
// while Pending (the level's grant is not written there yet) or Revoked.
// Max is the most its ceiling lets a level do.
type AssistantLevelWorkspace struct {
	WorkspaceID string              `json:"workspace_id"`
	Name        string              `json:"name"`
	Effective   string              `json:"effective,omitempty"`
	Max         string              `json:"max"`
	Ceiling     GrantCeiling        `json:"ceiling"`
	Pending     bool                `json:"pending,omitempty"`
	Revoked     bool                `json:"revoked,omitempty"`
	Pause       *DelegateScopePause `json:"pause,omitempty"`
}

// AssistantLevelChange is one saved change of the level.
type AssistantLevelChange struct {
	Version   int       `json:"version"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Words     string    `json:"words"`
	SourceRef string    `json:"source_ref"`
	Via       string    `json:"via"`
	At        time.Time `json:"at"`
}

// AssistantLevelGetResult is the caller's level (nil when none), the steps
// switched on, each workspace's level, the caller's and the server's
// Pause, and a page of changes, newest first; Before pages on and is
// empty on the last page.
type AssistantLevelGetResult struct {
	Level       *AssistantLevel           `json:"level"`
	StepsOn     []int                     `json:"steps_on"`
	Workspaces  []AssistantLevelWorkspace `json:"workspaces"`
	Pause       *DelegatePause            `json:"pause,omitempty"`
	ServerPause *DelegateScopePause       `json:"server_pause,omitempty"`
	Changes     []AssistantLevelChange    `json:"changes"`
	Before      string                    `json:"before,omitempty"`
}

type AssistantLevelSetResult struct {
	Level AssistantLevel `json:"level"`
}

// DelegateScopeParams names a workspace, or with Server the whole server.
type DelegateScopeParams struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	Server      bool   `json:"server,omitempty"`
}

// DelegateScopePause stops every Assistant in a workspace, or on the server
// when Server is true.
type DelegateScopePause struct {
	Server      bool      `json:"server,omitempty"`
	WorkspaceID string    `json:"workspace_id,omitempty"`
	PausedAt    time.Time `json:"paused_at"`
	PausedBy    string    `json:"paused_by"`
	Via         string    `json:"via"`
}

type DelegateScopePauseResult struct {
	Pause DelegateScopePause `json:"pause"`
}
