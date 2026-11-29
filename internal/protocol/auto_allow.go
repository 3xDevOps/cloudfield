package protocol

const (
	// MethodRunAutoAllowSet chooses whether Cloudfield answers one session's
	// agent permission requests without a person. It needs Steer; turning
	// it on is refused while another member holds the session's control.
	MethodRunAutoAllowSet = "run.auto_allow.set"
	// MethodPermissionPromptsSet turns the caller's own setting on or off:
	// with "allow", every session they launch is answered that way. Only a
	// dashboard may call it.
	MethodPermissionPromptsSet = "member.permission_prompts.set"
)

// FeatureAutoAllow marks a server that takes run.launch's permission_prompts
// and run.input.respond's always; an older one drops both and asks.
const FeatureAutoAllow = "auto-allow"

const (
	AutoAllowOn      = "on"
	AutoAllowOff     = "off"
	AutoAllowInherit = "inherit"

	// The always of an answer: for this session and the sessions under it,
	// or for every session the caller launched and launches.
	AlwaysSession = "session"
	AlwaysMember  = "member"

	PermissionPromptsAsk   = "ask"
	PermissionPromptsAllow = "allow"

	// ClientDashboard is the client a dashboard names in a call that
	// changes auto-allow, so the record says where the choice was made.
	ClientDashboard = "dashboard"
)

// AutoAllow is why a session's permission requests are answered without a
// person. From is "session" for its own choice, "parent" for the choice of
// a session above it and "member" for its owner's setting. SetBy is the
// member who chose, SetAt RFC 3339 and Client "dashboard", "cli" or
// "connector". It is absent while the session asks. Suspended is set while
// SetBy may not steer the session: requests wait for a person until they
// may again, and then are answered without anyone choosing anew.
type AutoAllow struct {
	From      string `json:"from"`
	SetBy     string `json:"set_by"`
	SetAt     string `json:"set_at"`
	Source    string `json:"source"`
	Client    string `json:"client"`
	Suspended bool   `json:"suspended,omitempty"`
}

// RunAutoAllowSetParams.State is "on", "off" or "inherit", which removes
// the session's own choice so it follows its parent or its owner's
// setting. Was is the session's own choice as the caller last read it,
// "on", "off" or "inherit" for none; the call is refused with CodeConflict
// when it is no longer that, so a call sent again after someone else's
// change cannot undo it. Client is ClientDashboard from a dashboard and
// empty otherwise.
type RunAutoAllowSetParams struct {
	RunID  string `json:"run_id"`
	State  string `json:"state"`
	Was    string `json:"was"`
	Client string `json:"client,omitempty"`
}

// PermissionPromptsSetParams.State is "ask" or "allow", and Was the setting
// as the caller last read it, checked as RunAutoAllowSetParams.Was is.
type PermissionPromptsSetParams struct {
	State  string `json:"state"`
	Was    string `json:"was"`
	Client string `json:"client"`
}

// PermissionPromptsResult is the caller's setting: State "ask" or "allow",
// SetAt when they chose "allow", and Sessions how many of their running
// sessions "allow" covers.
type PermissionPromptsResult struct {
	State    string `json:"state"`
	SetAt    string `json:"set_at,omitempty"`
	Sessions int    `json:"sessions"`
}
