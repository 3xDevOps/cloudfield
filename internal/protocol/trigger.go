package protocol

// Web request triggers: a tool such as Sentry or Datadog launches a
// template by sending a web request to the trigger's address.
const (
	// MethodTriggerList lists a workspace's triggers.
	MethodTriggerList = "trigger.list"
	// MethodTriggerSave creates or changes the trigger of a template and
	// tool (Launch: a trigger is a standing order for future sessions).
	MethodTriggerSave = "trigger.save"
	// MethodTriggerDelete removes a trigger and its address (Launch).
	MethodTriggerDelete = "trigger.delete"
	// MethodTriggerRequests lists the newest requests a template took.
	MethodTriggerRequests = "trigger.requests"
)

// Trigger is the wire form of a web request trigger. Its key is never
// part of it.
type Trigger struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	Template    string `json:"template"`
	// Provider is sentry, datadog, pagerduty, grafana or other.
	Provider string `json:"provider"`
	// URL is the address the tool sends to, empty while the server has no
	// edge.
	URL      string `json:"url,omitempty"`
	MemberID string `json:"member_id"`
	// HourlyLimit bounds the sessions it starts in any hour.
	HourlyLimit int `json:"hourly_limit"`
	// Signs marks a tool that signs with a secret of its own. NeedsSecret
	// is set until that secret is saved: every request is refused till then.
	Signs       bool   `json:"signs,omitempty"`
	NeedsSecret bool   `json:"needs_secret,omitempty"`
	CreatedAt   string `json:"created_at"`
	// LastRequestAt is when it last took a request with the right key.
	LastRequestAt string `json:"last_request_at,omitempty"`
}

// TriggerListParams selects one workspace's triggers.
type TriggerListParams struct {
	WorkspaceID string `json:"workspace_id"`
}

// TriggerListResult is the workspace's triggers by template. Unavailable
// says why none can be added, empty when they can.
type TriggerListResult struct {
	Triggers    []Trigger `json:"triggers"`
	Unavailable string    `json:"unavailable,omitempty"`
}

// TriggerSaveParams creates or changes the trigger of Template and
// Provider. HourlyLimit 0 keeps the saved limit, or 5 for a new trigger.
// Secret is the signing secret of a tool that signs. NewKey replaces the
// key of one that does not.
type TriggerSaveParams struct {
	WorkspaceID string `json:"workspace_id"`
	Template    string `json:"template"`
	Provider    string `json:"provider"`
	HourlyLimit int    `json:"hourly_limit,omitempty"`
	Secret      string `json:"secret,omitempty"`
	NewKey      bool   `json:"new_key,omitempty"`
	// TakeOver lets a workspace admin replace another member's trigger;
	// without it their save is refused like anyone else's.
	TakeOver bool `json:"take_over,omitempty"`
}

// TriggerSaveResult carries the stored trigger. Key is the key the server
// made, returned only by the save that made it.
type TriggerSaveResult struct {
	Trigger Trigger `json:"trigger"`
	Key     string  `json:"key,omitempty"`
}

// TriggerDeleteParams names the trigger to remove.
type TriggerDeleteParams struct {
	WorkspaceID string `json:"workspace_id"`
	ID          string `json:"id"`
}

// TriggerRequestsParams selects one template's requests.
type TriggerRequestsParams struct {
	WorkspaceID string `json:"workspace_id"`
	Template    string `json:"template"`
}

// TriggerRequest is one problem a tool reported, with its repeats. Title
// and Link are the tool's text.
type TriggerRequest struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Title    string `json:"title"`
	Link     string `json:"link,omitempty"`
	// State is queued, launched, limited, withdrawn or failed.
	State string `json:"state"`
	// Error is why a failed request started nothing, or what a queued one
	// waits for.
	Error string `json:"error,omitempty"`
	// Run is the session it started, absent once deleted.
	Run      *Run   `json:"run,omitempty"`
	Seen     int    `json:"seen"`
	Resolved bool   `json:"resolved,omitempty"`
	FirstAt  string `json:"first_at"`
	LastAt   string `json:"last_at"`
}

// TriggerRequestsResult is the newest requests, latest first.
type TriggerRequestsResult struct {
	Requests []TriggerRequest `json:"requests"`
}
