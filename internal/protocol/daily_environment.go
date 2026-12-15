package protocol

import (
	"encoding/json"
	"time"
)

const (
	// MethodDailyEnvironment changes the member's own environment or agents
	// as the card of the same params showed it.
	MethodDailyEnvironment = "daily.environment"
	// MethodDailyEnvironmentCard reads the card of a daily.environment and
	// its params pinned to what the card shows. It changes nothing.
	MethodDailyEnvironmentCard = "daily.environment.card"
)

// Actions of DailyEnvironmentParams.
const (
	DailyEnvironmentStop         = "stop"
	DailyEnvironmentReset        = "reset"
	DailyEnvironmentDraftRecipe  = "draft_recipe"
	DailyEnvironmentAgentInstall = "agent_install"
	DailyEnvironmentAgentRemove  = "agent_remove"
)

// DailyEnvironmentParams is one change to the member's own environment.
// Agent names the agent of an install or removal; agent_install takes
// Enhanced. DraftedAt and Pin are the server's: when a recipe card drafted
// its recipe, which the run drafts it as of, and the digest of the card it
// made, which the call runs only while it still holds.
type DailyEnvironmentParams struct {
	Action    string    `json:"action"`
	Agent     string    `json:"agent,omitempty"`
	Enhanced  bool      `json:"enhanced,omitempty"`
	DraftedAt time.Time `json:"drafted_at,omitzero"`
	Pin       string    `json:"pin,omitempty"`
}

// DailyEnvironmentResult is what a daily.environment did: the saved
// recipe's SHA-256, whether an agent is installed after an install and the
// server's line on a failed one, or the links a removal deleted. An
// install's output is not part of it.
type DailyEnvironmentResult struct {
	Revision          string   `json:"revision,omitempty"`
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
