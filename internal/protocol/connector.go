package protocol

// The connector methods manage the caller's remote MCP connectors
// (docs/connectors.md).
const (
	// MethodConnectorCode mints a one-use pairing code that authorizes a
	// connector to act as the caller, bound to the caller's edge device.
	MethodConnectorCode = "connector.code"
	// MethodConnectorList lists the caller's connectors.
	MethodConnectorList = "connector.list"
	// MethodConnectorRevoke removes one of the caller's connectors, or
	// anyone's for an admin.
	MethodConnectorRevoke = "connector.revoke"
)

// ConnectorControlV2 is a stored consent marker. Only a new grant can
// extend Stop and approve, never a refresh of an older grant.
const ConnectorControlV2 = "control-v2"

func NeedsControlV2(method string) bool {
	return method == MethodRunGitPush
}

// ConnectorControlV3 records consent to timed approvals. Refreshing a
// connector that predates that consent preserves its original permissions.
const ConnectorControlV3 = "control-v3"

func NeedsControlV3(method string) bool {
	return method == MethodMemberAllowForNow
}

// ConnectorCodeResult is the URL to add as a custom connector, the
// pairing code its consent page asks for, and when the code expires, in
// RFC 3339.
type ConnectorCodeResult struct {
	URL       string `json:"url"`
	Code      string `json:"code"`
	ExpiresAt string `json:"expires_at"`
}

// Connector is one authorized connector. ClientID is its OAuth client_id
// metadata URL; RedirectHost is the host that client returns to, such as
// chatgpt.com; DeviceID is the edge device its code was minted on, empty
// for none. Times are RFC 3339; LastUsedAt is empty until it first calls
// a tool.
type Connector struct {
	ID           string `json:"id"`
	MemberID     string `json:"member_id"`
	ClientID     string `json:"client_id"`
	ClientName   string `json:"client_name"`
	RedirectHost string `json:"redirect_host"`
	DeviceID     string `json:"device_id,omitempty"`
	// Resource is the connector URL the client was authorized for: the
	// universal <edge>/mcp or the server's own <edge>/mcp/<server id>.
	Resource string `json:"resource"`
	// Scopes are the scopes the member granted on the consent page: read,
	// and write and control when checked.
	Scopes     []string `json:"scopes"`
	CreatedAt  string   `json:"created_at"`
	LastUsedAt string   `json:"last_used_at,omitempty"`
	// ExpiresAt is the sign-in deadline, which moves with each refresh.
	ExpiresAt string `json:"expires_at,omitempty"`
	// Notice is set when the edge's verified notices say the address of
	// Resource is retiring or retired.
	Notice *ConnectorNotice `json:"notice,omitempty"`
}

// ConnectorNotice is what the server's edge says about the address a
// connector was added at. State is "retiring", where it still works, or
// "retired", where it no longer does; URL is Resource's path at the
// address the edge names instead, empty while the server does not take
// connectors there or the notice came with the edge's pin. Date,
// YYYY-MM-DD or empty, is when the edge's operator plans to retire it,
// text for people.
type ConnectorNotice struct {
	State string `json:"state"`
	URL   string `json:"url,omitempty"`
	Date  string `json:"date,omitempty"`
}

// ConnectorSignOut is a member's recent sign-out. ID dismisses only this
// record. Reason is "expired", "reused" or absent. SignedOutAt is RFC 3339.
type ConnectorSignOut struct {
	ID           string `json:"id"`
	ClientName   string `json:"client_name"`
	RedirectHost string `json:"redirect_host"`
	SignedOutAt  string `json:"signed_out_at"`
	Reason       string `json:"reason,omitempty"`
}

// ConnectorListResult is the caller's connectors and how the caller adds
// one. URL is the connector URL to add, empty while the server has no
// edge; UniversalURL is the edge's one URL for every server, empty while
// the edge does not serve it, and differs from URL for a member with no
// GitHub account bound. UniversalURLs are the universal URLs at every
// relay origin of the edge the server takes connectors at, UniversalURL
// among them; a connector at any of them is at the universal URL. URL and
// UniversalURL are at the address the edge names instead of a retiring or
// retired one, when the edge takes connectors there. SignIn
// is set when URL's consent page takes the caller's edge sign-in instead
// of a pairing code.
type ConnectorListResult struct {
	Connectors    []Connector        `json:"connectors"`
	SignedOut     []ConnectorSignOut `json:"signed_out,omitempty"`
	URL           string             `json:"url,omitempty"`
	URLRetired    bool               `json:"url_retired,omitempty"`
	UniversalURL  string             `json:"universal_url,omitempty"`
	UniversalURLs []string           `json:"universal_urls,omitempty"`
	SignIn        bool               `json:"sign_in"`
}

type ConnectorRevokeParams struct {
	ConnectorID string `json:"connector_id"`
}

// ConnectorDismissParams is the in-person form of connector.revoke for
// dismissing a sign-out. The response is an empty object.
type ConnectorDismissParams struct {
	ConnectorRevokeParams
	Dismiss bool `json:"dismiss,omitempty"`
}

// ConnectorRevokeResult is the connector as it was before its removal.
type ConnectorRevokeResult struct {
	Connector Connector `json:"connector"`
}
