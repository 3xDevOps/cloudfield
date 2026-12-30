package protocol

// Launch defaults methods act only on the caller's own saved choices,
// admins included. Saved defaults grant nothing: every launch is authorized
// as run.launch is.
const (
	MethodLaunchDefaultsGet = "launch.defaults.get"
	MethodLaunchDefaultsSet = "launch.defaults.set"
)

const (
	LaunchDefaultsMaxAgents = 32
	// LaunchDefaultsMaxAgentName is in bytes.
	LaunchDefaultsMaxAgentName = 64
)

// The surfaces a save is recorded from: the built-in assistant, or the
// member's own client (the dashboard or the cloudfield CLI).
const (
	LaunchSourceMember    = "member"
	LaunchSourceAssistant = "assistant"
)

// LaunchDefaults are the launch choices a member saved. Empty fields were
// not chosen and keep run.launch's own defaults.
type LaunchDefaults struct {
	// Agent is the agent a launch preselects.
	Agent string `json:"agent,omitempty"`
	// Agents are the mode and model last chosen for each agent, keyed by
	// agent name.
	Agents map[string]AgentLaunchDefault `json:"agents,omitempty"`
	// Legacy clients may name only the caller and cannot enable fallback.
	AccountMemberID string                 `json:"account_member_id,omitempty"`
	Fallback        *LaunchFallbackDefault `json:"fallback,omitempty"`
	// Permission is the tier the dashboard preselects: "root", "default" or
	// "isolated".
	Permission string `json:"permission,omitempty"`
}

// AgentLaunchDefault.Mode is "tui", "headless", "acp" or empty.
type AgentLaunchDefault struct {
	Mode  string `json:"mode,omitempty"`
	Model string `json:"model,omitempty"`
}

// LaunchFallbackDefault lets the server reject obsolete routing requests.
type LaunchFallbackDefault struct {
	Policy string   `json:"policy"`
	Order  []string `json:"order,omitempty"`
}

// LaunchDefaultsSetParams replaces the caller's saved defaults with
// Defaults, or deletes them with Clear. Revision is the one the caller last
// read, 0 when none were saved; a stale one is refused with CodeConflict
// and the current LaunchDefaultsResult as the error's data.
type LaunchDefaultsSetParams struct {
	Defaults *LaunchDefaults `json:"defaults,omitempty"`
	Clear    bool            `json:"clear,omitempty"`
	Revision int64           `json:"revision"`
}

// LaunchDefaultsResult is the caller's saved defaults, checked when read.
// Revision 0 means none are saved. Invalid lists each saved choice a launch
// could not use now and Unknown each one it could not check; both
// stay saved until replaced.
type LaunchDefaultsResult struct {
	Revision  int64                `json:"revision"`
	Defaults  LaunchDefaults       `json:"defaults"`
	Source    string               `json:"source,omitempty"`
	UpdatedAt string               `json:"updated_at,omitempty"`
	Invalid   []LaunchDefaultIssue `json:"invalid,omitempty"`
	Unknown   []LaunchDefaultIssue `json:"unknown,omitempty"`
	// PermissionPrompts is the caller's live setting.
	PermissionPrompts PermissionPromptsResult `json:"permission_prompts"`
	// LaunchPermissionPrompts is the choice for new sessions only.
	LaunchPermissionPrompts string `json:"launch_permission_prompts,omitempty"`
}

// LaunchDefaultIssue names a saved field ("agent", "agents.<name>",
// "agents.<name>.mode" or "agents.<name>.model"), its value and why it is invalid or unknown.
type LaunchDefaultIssue struct {
	Field  string `json:"field"`
	Value  string `json:"value"`
	Reason string `json:"reason"`
}
