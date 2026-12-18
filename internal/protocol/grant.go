package protocol

import "time"

// Grant methods write only the caller's own grants and Pause. Neither the
// Assistant nor a connector may call grant.set, grant.revoke, ceiling.set
// or delegate.resume; the Assistant may read and call delegate.pause. A
// connector may call none of them.
const (
	MethodGrantGet       = "grant.get"
	MethodGrantSet       = "grant.set"
	MethodGrantRevoke    = "grant.revoke"
	MethodCeilingGet     = "ceiling.get"
	MethodCeilingSet     = "ceiling.set"
	MethodDelegatePause  = "delegate.pause"
	MethodDelegateResume = "delegate.resume"
)

type GrantWorkspaceParams struct {
	WorkspaceID string `json:"workspace_id"`
}

// GrantSetParams writes the caller's grant in a workspace. BaseVersion is
// the grant's version the caller read, 0 when it had none.
type GrantSetParams struct {
	WorkspaceID  string     `json:"workspace_id"`
	Capabilities []string   `json:"capabilities"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	BaseVersion  int        `json:"base_version"`
}

// CeilingSetParams writes a workspace's ceiling from Level's preset or
// from Capabilities, exactly one of them; an empty list of capabilities
// is a ceiling of nothing. BaseVersion is the ceiling's
// version the caller read, 0 for the default.
type CeilingSetParams struct {
	WorkspaceID  string   `json:"workspace_id"`
	Level        string   `json:"level,omitempty"`
	Capabilities []string `json:"capabilities"`
	BaseVersion  int      `json:"base_version"`
}

// Grant is the current version of what a member lets their Assistant do in
// one workspace. A revoked grant has no capabilities. Level is the level
// that wrote it, at LevelVersion, and empty for one set by capabilities;
// RuleID is the rule that wrote it, if any.
type Grant struct {
	ID           string     `json:"id"`
	WorkspaceID  string     `json:"workspace_id"`
	Version      int        `json:"version"`
	Capabilities []string   `json:"capabilities"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	Revoked      bool       `json:"revoked,omitempty"`
	Level        string     `json:"level,omitempty"`
	LevelVersion int        `json:"level_version,omitempty"`
	RuleID       string     `json:"rule_id,omitempty"`
	WrittenVia   string     `json:"written_via"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// GrantCeiling is the most any grant in a workspace reaches. Version 0 is
// the default no admin has changed. Level is the level it was set from,
// empty for one set by capabilities.
type GrantCeiling struct {
	WorkspaceID  string    `json:"workspace_id"`
	Version      int       `json:"version"`
	Capabilities []string  `json:"capabilities"`
	Level        string    `json:"level,omitempty"`
	WrittenBy    string    `json:"written_by,omitempty"`
	UpdatedAt    time.Time `json:"updated_at,omitzero"`
}

// DelegatePause stops every grant of its member until they resume.
type DelegatePause struct {
	PausedAt time.Time `json:"paused_at"`
	Via      string    `json:"via"`
}

// GrantGetResult is the caller's grant (nil when none), the workspace's
// ceiling and the caller's Pause (nil when not paused).
type GrantGetResult struct {
	Grant   *Grant         `json:"grant"`
	Ceiling GrantCeiling   `json:"ceiling"`
	Pause   *DelegatePause `json:"pause"`
}

type GrantResult struct {
	Grant Grant `json:"grant"`
}

// CeilingResult is a workspace's ceiling, the Pause of its Assistants and
// the Pause of the server's, each nil when not paused.
type CeilingResult struct {
	Ceiling     GrantCeiling        `json:"ceiling"`
	Pause       *DelegateScopePause `json:"pause,omitempty"`
	ServerPause *DelegateScopePause `json:"server_pause,omitempty"`
}

type DelegatePauseResult struct {
	Pause DelegatePause `json:"pause"`
}

// DelegateResumeResult.Resumed is false when the caller was not paused.
type DelegateResumeResult struct {
	Resumed bool `json:"resumed"`
}
