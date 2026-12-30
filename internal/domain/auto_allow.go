package domain

// Where a session's auto-allow comes from.
const (
	AutoAllowSession = "session"
	AutoAllowParent  = "parent"
	AutoAllowMember  = "member"
)

// Where the auto-allow choice came from. Default has no client.
// Handoff and SteerLost are the server's own off rows: a handoff, and a
// choice whose chooser may no longer steer the session.
const (
	AutoAllowSourceForNow    = "for-now"
	AutoAllowSourceDefault   = "default"
	AutoAllowSourceCard      = "card"
	AutoAllowSourceLaunch    = "launch"
	AutoAllowSourceSettings  = "settings"
	AutoAllowSourceHandoff   = "handoff"
	AutoAllowSourceSteerLost = "steer-lost"

	AutoAllowClientDashboard = "dashboard"
	AutoAllowClientCLI       = "cli"
	AutoAllowClientConnector = "connector"
)

// AutoAllowToolKind reports whether kind is an ACP tool kind Always allow
// answers for: never a plan or other change of mode (switch_mode), no kind,
// or one ACP does not name.
func AutoAllowToolKind(kind string) bool {
	switch kind {
	case "read", "edit", "delete", "move", "search", "execute", "think", "fetch", "other":
		return true
	}
	return false
}

// PermissionPrompts is a launch's choice for its agent's permission
// requests; empty follows the launching member's setting.
type PermissionPrompts string

const (
	PermissionPromptsAsk   PermissionPrompts = "ask"
	PermissionPromptsAllow PermissionPrompts = "allow"
)

func (p PermissionPrompts) Valid() bool {
	return p == "" || p == PermissionPromptsAsk || p == PermissionPromptsAllow
}
