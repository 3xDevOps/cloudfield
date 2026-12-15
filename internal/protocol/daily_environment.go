package protocol

import "encoding/json"

const (
	// MethodDailyEnvironment changes the member's own environment, agent
	// config or agents as the card of the same params showed it.
	MethodDailyEnvironment = "daily.environment"
	// MethodDailyEnvironmentCard reads the card of a daily.environment and
	// its params pinned to what the card shows. It changes nothing.
	MethodDailyEnvironmentCard = "daily.environment.card"
)

// Actions of DailyEnvironmentParams.
const (
	DailyEnvironmentStop            = "stop"
	DailyEnvironmentReset           = "reset"
	DailyEnvironmentDraftRecipe     = "draft_recipe"
	DailyEnvironmentConfigWrite     = "config_write"
	DailyEnvironmentProfilePush     = "profile_push"
	DailyEnvironmentProfileRollback = "profile_rollback"
	DailyEnvironmentAgentInstall    = "agent_install"
	DailyEnvironmentAgentRemove     = "agent_remove"
	DailyEnvironmentAgentRegister   = "agent_register"
)

// Limits of a profile push from the Assistant: what its card shows whole.
const (
	DailyProfilePushMaxFiles = 10
	DailyProfilePushMaxBytes = 64 << 10
)

// DailyEnvironmentParams is one change to the member's own environment.
// Agent names the agent of a config, profile or agent action. config_write
// takes Path and Edits for an existing file, each Old found once, or
// Content for a new one; profile_push takes Files; profile_rollback takes
// SnapshotID; agent_install takes Enhanced; agent_register takes
// Definition. Pin is the server's: the digest of the card it made, which
// the call runs only while it still holds.
type DailyEnvironmentParams struct {
	Action     string                 `json:"action"`
	Agent      string                 `json:"agent,omitempty"`
	Path       string                 `json:"path,omitempty"`
	Edits      []DailyEdit            `json:"edits,omitempty"`
	Content    *string                `json:"content,omitempty"`
	Files      []DailyEnvironmentFile `json:"files,omitempty"`
	SnapshotID string                 `json:"snapshot_id,omitempty"`
	Enhanced   bool                   `json:"enhanced,omitempty"`
	Definition *AgentDefinition       `json:"definition,omitempty"`
	Pin        string                 `json:"pin,omitempty"`
}

// DailyEnvironmentFile is one text file of a profile push, by its path in
// the agent's config folder.
type DailyEnvironmentFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// DailyEnvironmentResult is what a daily.environment did: a written
// file's SHA-256, the agent config snapshot now current, whether an agent
// is installed after an install and the server's line on a failed one, or
// the links a removal deleted. An install's output is not part of it.
type DailyEnvironmentResult struct {
	Revision          string   `json:"revision,omitempty"`
	SnapshotID        string   `json:"snapshot_id,omitempty"`
	Installed         *bool    `json:"installed,omitempty"`
	EnhancedInstalled *bool    `json:"enhanced_installed,omitempty"`
	Error             string   `json:"error,omitempty"`
	Removed           []string `json:"removed,omitempty"`
}

// DailyEnvironmentCardResult is the card of a daily.environment and its
// params with the pin of that card.
type DailyEnvironmentCardResult struct {
	Params json.RawMessage `json:"params"`
	Card   DailyCard       `json:"card"`
}
