package protocol

import (
	"errors"
	"time"
)

// A member's logins of an agent: the default login in their home and the
// logins they added. Every method acts on the caller's own logins.
// Named Codex logins require FeatureCodexLogins and are always private.
const (
	// MethodAgentLoginList lists the caller's logins of an agent, the
	// default login first when they added none.
	MethodAgentLoginList = "agent.login.list"
	// MethodAgentLoginAdd starts adding a login: it reserves a login id,
	// whose sign-in then runs in a terminal opened with
	// TerminalRequest.AgentLogin.
	MethodAgentLoginAdd = "agent.login.add"
	// MethodAgentLoginResult waits for a sign-in to end and returns the new
	// login, or the reason it was not added.
	MethodAgentLoginResult = "agent.login.result"
	// MethodAgentLoginCancel ends the caller's running sign-in and removes
	// what it made, waiting up to AgentLoginCancelWait for it to end.
	MethodAgentLoginCancel = "agent.login.cancel"
	// MethodAgentLoginCheck asks whether the caller may sign their default
	// login in again now, before a client types its sign-in into their
	// Environment terminal. While sessions of that agent use the default
	// login it refuses with CodeConflict, naming the caller's own sessions
	// and counting their teammates'. It takes AgentLoginParams without a login id.
	MethodAgentLoginCheck     = "agent.login.check"
	MethodAgentLoginAPIKey    = "agent.login.api_key"
	MethodAgentLoginRename    = "agent.login.rename"
	MethodAgentLoginRemove    = "agent.login.remove"
	MethodAgentLoginOrder     = "agent.login.order"
	MethodAgentLoginAutomatic = "agent.login.automatic"
	// MethodAgentLoginShare sets whether the caller's account shares reach
	// a login; turning it off moves teammates' running sessions off it.
	MethodAgentLoginShare = "agent.login.share"
	// MethodAgentLoginUsageCredits sets whether sessions keep choosing a
	// Claude subscription login at its plan limit, where Claude Code spends
	// the account's paid usage credits. It neither turns those on nor buys
	// them.
	MethodAgentLoginUsageCredits = "agent.login.usage_credits"
	// MethodAgentLoginUsageLimit sets the used percent of its five-hour or
	// seven-day window at which sessions stop choosing a Claude subscription
	// login. It stops no session already on the login.
	MethodAgentLoginUsageLimit = "agent.login.usage_limit"
)

// A sign-in agent.login.add reserved waits AgentLoginSignInOpenWithin for
// its terminal; its container then takes up to AgentLoginSignInProvision to
// start and the sign-in up to AgentLoginSignInTimeout to run.
// agent.login.result waits through all three.
const (
	AgentLoginSignInOpenWithin = 10 * time.Minute
	AgentLoginSignInProvision  = 5 * time.Minute
	AgentLoginSignInTimeout    = 15 * time.Minute
	AgentLoginCancelWait       = AgentLoginSignInProvision + time.Minute
)

const MaxCodexAPIKeyBytes = 4096

const FeatureCodexLogins = "codex-logins"

type AgentLoginAPIKeyParams struct {
	Name        string `json:"name,omitempty"`
	LoginID     string `json:"login_id,omitempty"`
	Agent       string `json:"agent"`
	APIKey      string `json:"api_key"`
	Replace     bool   `json:"replace,omitempty"`
	GatewayLink string `json:"gateway_link,omitempty"`
}

func ValidateCodexAPIKey(key string) error {
	if len(key) == 0 || len(key) > MaxCodexAPIKeyBytes {
		return errors.New("the OpenAI API key must be 1 to 4096 bytes")
	}
	for _, c := range key {
		if c < '!' || c > '~' {
			return errors.New("enter one OpenAI API key without spaces or line breaks")
		}
	}
	return nil
}

// AgentLoginShareParams sets a login's use-for-shares switch; Shared is
// required.
type AgentLoginShareParams struct {
	Agent   string `json:"agent"`
	LoginID string `json:"login_id"`
	Shared  *bool  `json:"shared"`
}

// AgentLoginParams names an agent, and for most methods one of the caller's
// logins of it: "default" or an added login's "lgn-" id.
type AgentLoginParams struct {
	Agent   string `json:"agent"`
	LoginID string `json:"login_id,omitempty"`
}

// AgentLoginListParams names an agent, and a workspace whose sessions the
// caller asks PaidBy of.
type AgentLoginListParams struct {
	Agent       string `json:"agent"`
	WorkspaceID string `json:"workspace_id,omitempty"`
}

// AgentLoginAddParams names the agent and the new login. Codex takes
// Name or Replace and refuses Shared and Console. For Claude, Shared is whether
// the login starts on for shares; the server remembers it as the caller's
// ShareNew. Absent, the login follows ShareNew. A login billed per use
// starts off either way. Replace, an added login's id, signs that login in
// again instead: Name and Shared are ignored, and on success the sign-in's
// files replace the login's, which keeps its id, name, place and switches.
// Console runs the agent's Anthropic Console sign-in
// (AgentInfo.ConsoleLoginCommand) instead of its subscription one for a new
// login. For Replace the kind the login recorded decides: a Console login
// runs the Console sign-in without Console, Console on a subscription login
// is refused, and Console is used only for a login of unknown kind.
type AgentLoginAddParams struct {
	Agent   string `json:"agent"`
	Name    string `json:"name"`
	Shared  *bool  `json:"shared,omitempty"`
	Replace string `json:"replace,omitempty"`
	Console bool   `json:"console,omitempty"`
}

// AgentLoginAddResult is the id the sign-in terminal opens with.
type AgentLoginAddResult struct {
	LoginID string `json:"login_id"`
}

type AgentLoginRenameParams struct {
	Agent   string `json:"agent"`
	LoginID string `json:"login_id"`
	Name    string `json:"name"`
}

// AgentLoginOrderParams is every one of the caller's logins of the agent,
// "default" included, first to last.
type AgentLoginOrderParams struct {
	Agent    string   `json:"agent"`
	LoginIDs []string `json:"login_ids"`
}

// AgentLoginAutomaticParams sets a login's automatic switch; Automatic is
// required.
type AgentLoginAutomaticParams struct {
	Agent     string `json:"agent"`
	LoginID   string `json:"login_id"`
	Automatic *bool  `json:"automatic"`
}

// AgentLoginUsageCreditsParams sets a login's usage-credits switch;
// UsageCredits is required.
type AgentLoginUsageCreditsParams struct {
	Agent        string `json:"agent"`
	LoginID      string `json:"login_id"`
	UsageCredits *bool  `json:"usage_credits"`
}

// AgentLoginUsageLimitParams sets a login's usage limit; UsageLimit is
// required, a percent from 5 to 100 in steps of 5.
type AgentLoginUsageLimitParams struct {
	Agent      string `json:"agent"`
	LoginID    string `json:"login_id"`
	UsageLimit *int   `json:"usage_limit"`
}

// AgentLoginListResult lists the logins in the order Cloudfield tries them,
// and the caller's running sign-in, if any. ShareNew is the shared choice
// of the caller's last agent.login.add that carried one, true when none
// did. AddedRefused, when set, is why no added login of the agent can
// start the caller's sessions on this server, the server's words verbatim;
// a sign-in of a new login is refused with them. PaidBy, set only for a
// request that names a workspace, is what signs the agent in there whatever
// the login, such as a workspace variable; empty when nothing does.
type AgentLoginListResult struct {
	Agent        string            `json:"agent"`
	Logins       []AgentLogin      `json:"logins"`
	SignIn       *AgentLoginSignIn `json:"sign_in,omitempty"`
	ShareNew     bool              `json:"share_new"`
	AddedRefused string            `json:"added_refused,omitempty"`
	PaidBy       *string           `json:"paid_by,omitempty"`
}

// AgentLoginSignIn is a running sign-in: the login id its terminal opens
// with, the name the login gets, the added login it signs in again when it
// does, whether it runs the Anthropic Console sign-in, and when the server
// ends it if it has not ended by then.
type AgentLoginSignIn struct {
	LoginID  string    `json:"login_id"`
	Name     string    `json:"name"`
	Replaces string    `json:"replaces,omitempty"`
	Console  bool      `json:"console,omitempty"`
	EndsAt   time.Time `json:"ends_at"`
}

// AgentLogin is one login. Kind is "subscription", "console" (a keyless
// Anthropic Console sign-in) or "api_key";
// empty when Cloudfield finds none. Plan, Email and the organisation are
// what Claude Code recorded at sign-in, empty when it recorded none.
// PerUse is a login billed per use rather than by a subscription's windows.
// Shared is whether the caller's account shares reach the login.
// UsageCredits is whether sessions keep choosing it at its plan limit, which
// UsageLimit below 100 keeps them from reaching.
// UsageLimit is the used percent at which sessions stop choosing it, 100
// where its owner set none, and unset on another agent's login.
// CreditsRefusedUntil is set while Cloudfield passes such a login over at
// that limit, after its owner's session was refused there. UsingCreditsAt is
// when a session last reported spending the account's usage credits, unset
// once one reports otherwise or the login's usage reads below its limit.
// Problem is why an added login cannot sign its agent in, the words a launch on it is
// refused with; empty when it can.
type AgentLogin struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Kind             string `json:"kind,omitempty"`
	Plan             string `json:"plan,omitempty"`
	Email            string `json:"email,omitempty"`
	OrganizationID   string `json:"organization_id,omitempty"`
	OrganizationName string `json:"organization_name,omitempty"`
	PerUse           bool   `json:"per_use,omitempty"`
	Automatic        bool   `json:"automatic"`
	Shared           bool   `json:"shared"`
	UsageCredits     bool   `json:"usage_credits,omitempty"`
	UsageLimit       int    `json:"usage_limit,omitempty"`
	Position         int    `json:"position"`
	Problem          string `json:"problem,omitempty"`

	CreditsRefusedUntil *time.Time              `json:"credits_refused_until,omitempty"`
	UsingCreditsAt      *time.Time              `json:"using_credits_at,omitempty"`
	ModelRefusals       map[string]ModelRefusal `json:"model_refusals,omitempty"`
}

// ModelRefusal is the remaining hold on a model the login could not serve.
type ModelRefusal struct {
	Until      time.Time `json:"until"`
	KnownReset bool      `json:"known_reset,omitempty"`
}
