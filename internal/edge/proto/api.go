package edgeproto

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Edge HTTP paths. An edge answers on two origins, which one process may
// serve: the relay origin, which servers enroll with and clients connect
// through, and the sign-in origin, which signs people in and serves the
// client API. Each block below names the origin that serves its paths. A
// client that knows only the relay origin reads the sign-in origin from
// PathEdgeInfo.
//
// Every /v1 request authenticates with "Authorization: Bearer <token>":
// the device token for client paths, the open's ticket for
// PathServerData. PathServerControl authenticates by the enrollment
// signature, and PathEdgeInfo, PathDeviceStart and PathDeviceToken need
// no token. The edge authenticates nothing on the MCP paths: it relays
// each request, of any method, to the server the path names, which
// authenticates it. The patterns with a {name} segment are http.ServeMux
// patterns; build concrete paths with the functions below.

// Paths served on the relay origin.
const (
	PathEdgeInfo      = "/v1/edge"
	PathServerControl = "/v1/server/control"
	PathServerData    = "/v1/server/data/{conn_id}"
	PathConnect       = "/v1/connect/{server_id}"
	// PathClaimConnect opens a connection of KindClaim. The edge refuses
	// it with RefusalClaimed for a server that has an owner.
	PathClaimConnect = "/v1/connect/{server_id}/claim"
	// PathMCP, every path below it, and the OAuth metadata paths for it
	// (RFC 9728 and RFC 8414) reach the server's MCP connector endpoint
	// over KindHTTP connections, with the path and query unchanged.
	PathMCP                   = "/mcp/{server_id}"
	PathMCPResourceMetadata   = "/.well-known/oauth-protected-resource/mcp/{server_id}"
	PathMCPAuthServerMetadata = "/.well-known/oauth-authorization-server/mcp/{server_id}"
)

// Paths served on the sign-in origin.
const (
	PathDeviceStart = "/v1/device/start"
	PathDeviceToken = "/v1/device/token"
	PathLogout      = "/v1/device/logout"
	PathServers     = "/v1/servers"
	PathAccount     = "/v1/account"
	// PathAccountPage is the Account page, where a browser that signed in
	// within the last few minutes deletes the account.
	PathAccountPage = "/account"
)

// Paths served on a regional relay's origin. PathRegionalConn takes either
// side of a connection, each with "Authorization: Bearer <pass>", its
// RegionalPass; the side comes from the pass. PathRegionalInfo needs no
// token.
const (
	PathRegionalInfo = "/v1/relay"
	PathRegionalConn = "/v1/relay/conn/{conn_id}"
)

// DataPath is the path a server dials to attach the data socket of connID.
func DataPath(connID string) string { return "/v1/server/data/" + connID }

// RegionalConnPath is the path either side of connID dials at a regional
// relay.
func RegionalConnPath(connID string) string { return "/v1/relay/conn/" + connID }

// ConnectPath is the path a client dials to reach serverID.
func ConnectPath(serverID string) string { return "/v1/connect/" + serverID }

// ClaimConnectPath is the path a client dials to claim serverID.
func ClaimConnectPath(serverID string) string { return "/v1/connect/" + serverID + "/claim" }

// MCPPath is the URL path of serverID's MCP connector endpoint.
func MCPPath(serverID string) string { return "/mcp/" + serverID }

// HeaderVersion carries the sender's protocol Version on client requests
// and on edge responses.
const HeaderVersion = "Cloudfield-Edge-Version"

// HeaderClientAddr carries, on each request the edge relays over a
// KindHTTP connection, the client address as Open.ClientAddr does:
// edge-asserted, for logs and rate limits only, never for
// authentication. A client cannot set it: the edge replaces any it sends.
const HeaderClientAddr = "Cloudfield-Edge-Client-Addr"

// HeaderRelayOrigin carries, on each request the edge relays over a
// KindHTTP connection, the relay origin the client sent it to. An edge
// replaces any a client sends from VersionRelayOrigin on; an earlier one
// passes it through, so a server ignores it below that version.
const HeaderRelayOrigin = "Cloudfield-Edge-Relay-Origin"

// HeaderRegionalRelay is RegionalRelayAccept on a client's request to
// ConnectPath: the client can follow the edge to a regional relay. The
// edge may then answer 200 instead of the upgrade, with the relay's
// origin in HeaderRegionalRelay and the client side's RegionalPass in
// HeaderRegionalPass.
const (
	HeaderRegionalRelay = "Cloudfield-Edge-Regional-Relay"
	HeaderRegionalPass  = "Cloudfield-Edge-Regional-Pass"
	RegionalRelayAccept = "accept"
)

// MaxRequestBodySize bounds the JSON body of any edge API request.
const MaxRequestBodySize = 64 << 10

// MaxHTTPBodySize bounds the body of a request the edge relays over a
// KindHTTP connection; a larger one is refused with 413.
const MaxHTTPBodySize = 1 << 20

// ErrorBody is the JSON body of every refused edge API request. Retired
// is set on the 410 Gone of a retired address of the edge.
type ErrorBody struct {
	Error   string   `json:"error"`
	Retired *Retired `json:"retired,omitempty"`
}

// Retired names the relay origin that replaces a retired one.
type Retired struct {
	Replacement string `json:"replacement"`
}

// Refusal is a refusal message the edge sends as ErrorBody.Error, with the
// HTTP status from Status. The claim code refusals are the server's: it
// sends their text as the SSH authentication banner of a claim connection.
type Refusal string

const (
	RefusalTokenRequired Refusal = "device token required"
	RefusalTokenRevoked  Refusal = "device token revoked"
	RefusalNotMember     Refusal = "not a member of this server"
	RefusalUnknownServer Refusal = "unknown server"
	RefusalNotConnected  Refusal = "server is not connected to the edge"
	RefusalNotClaimed    Refusal = "server is connected to the edge but not claimed"
	RefusalLeaving       Refusal = "server is leaving the edge and accepts no new claims"
	// RefusalClaimUnsigned refuses a claim of a server whose control
	// messages on its connection are not signed, and an ownership report
	// sent on such a connection. RefusalClaimDSA is its text for a server
	// with a DSA host key, which signs none. RefusalNoFirstMessage refuses
	// a claim of a server whose connection sent no message by the end of
	// its enrollment, so the edge cannot tell whether it signs.
	RefusalClaimUnsigned Refusal = "this server does not sign its control messages to the edge (sign_frames), which a claim through the edge needs; " +
		"update the server to a release that has it, then claim again"
	RefusalClaimDSA Refusal = "this server's host key is DSA, which never signs control messages to the edge (sign_frames), which a claim through the edge needs; " +
		"the server needs a host key of another type"
	RefusalNoFirstMessage Refusal = "the server sent no control message within 10 seconds of connecting to the edge; claim again"
	// RefusalBusy refuses an enrollment whose write to the edge's database
	// could not start within the store's writer wait.
	RefusalBusy           Refusal = "the edge is busy and could not record this in time; try again shortly"
	RefusalNotAttached    Refusal = "server did not attach"
	RefusalTooMany        Refusal = "too many attempts"
	RefusalConnLimit      Refusal = "connection limit reached"
	RefusalClaimWrong     Refusal = "claim code is wrong"
	RefusalClaimExpired   Refusal = "claim code expired"
	RefusalClaimExhausted Refusal = "claim code has no attempts left"
	RefusalClaimed        Refusal = "server is already claimed"
	RefusalServerBlocked  Refusal = "server is blocked by this edge's operator"
	RefusalAccountBlocked Refusal = "account is blocked by this edge's operator"
	// RefusalIdentityStale refuses an account an invitation would admit
	// but whose login and email are older than IdentityMaxAge.
	RefusalIdentityStale Refusal = "your login and email were last confirmed over 24 hours ago; open this edge in a browser to confirm them, then retry"
)

func (r Refusal) Error() string { return string(r) }

// Status is the HTTP status the edge sends with r: 403 for a refusal text
// this package does not name, such as a server's OpenResult.Error.
func (r Refusal) Status() int {
	switch r {
	case RefusalTokenRequired, RefusalTokenRevoked:
		return http.StatusUnauthorized
	case RefusalNotMember, RefusalServerBlocked, RefusalAccountBlocked, RefusalIdentityStale:
		return http.StatusForbidden
	case RefusalUnknownServer:
		return http.StatusNotFound
	case RefusalClaimed, RefusalNotClaimed:
		return http.StatusConflict
	case RefusalTooMany, RefusalConnLimit:
		return http.StatusTooManyRequests
	case RefusalNotConnected, RefusalLeaving, RefusalNoFirstMessage, RefusalBusy:
		return http.StatusServiceUnavailable
	case RefusalNotAttached:
		return http.StatusGatewayTimeout
	}
	return http.StatusForbidden
}

// Device authorization (RFC 8628 shape). A client posts DeviceStartRequest
// to PathDeviceStart, shows VerificationURI and UserCode, then polls
// PathDeviceToken every Interval seconds. Until the person confirms, the
// edge answers 400 with ErrorBody.Error set to one of the Device* states;
// on DeviceSlowDown the client adds 5 seconds to its interval.
const (
	DevicePending  = "authorization_pending"
	DeviceSlowDown = "slow_down"
	DeviceDenied   = "access_denied"
	DeviceExpired  = "expired_token"
)

// DeviceStartRequest registers a client install: its label and its device
// key as an authorized_keys line. RelayOrigin is the relay origin the
// client signs in for; an edge that does not know the field ignores it.
type DeviceStartRequest struct {
	Label       string `json:"label"`
	Key         string `json:"key"`
	RelayOrigin string `json:"relay_origin,omitempty"`
}

// Validate checks the label and parses the key.
func (r DeviceStartRequest) Validate() error {
	if !validRequiredText(r.Label, maxIDText) {
		return errors.New("edgeproto: device label is empty, too long or has control characters")
	}
	_, err := ParseDeviceKey(r.Key)
	return err
}

// DeviceStartResponse starts the authorization. VerificationURI holds no
// secret; the person types UserCode there.
type DeviceStartResponse struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

// DeviceTokenRequest polls for the device token.
type DeviceTokenRequest struct {
	DeviceCode string `json:"device_code"`
}

// DeviceTokenResponse is the approved result: the device token (shown only
// here), the device it belongs to and the signed-in account.
type DeviceTokenResponse struct {
	Token   string      `json:"token"`
	Device  Device      `json:"device"`
	Account AccountInfo `json:"account"`
}

// ServerKind says who runs a server, and so who can read its workspaces.
type ServerKind string

const (
	// ServerSelfHosted runs on hardware its owner operates.
	ServerSelfHosted ServerKind = "self-hosted"
	// ServerHosted is a server its operator's program made: the edge
	// records it only from a signed order (cloudfield-edge servers provision).
	ServerHosted ServerKind = "hosted"
)

// ParseServerKind returns the kind s names. An empty s is
// ServerSelfHosted: an edge that sends no kind predates hosted servers.
func ParseServerKind(s string) (ServerKind, error) {
	switch k := ServerKind(s); k {
	case "":
		return ServerSelfHosted, nil
	case ServerSelfHosted, ServerHosted:
		return k, nil
	}
	return "", fmt.Errorf("edgeproto: unknown server kind %q, want %s or %s", s, ServerSelfHosted, ServerHosted)
}

// ServerInfo is one server reachable by the account: as a member, with the
// member's role, or as an invitee, with the invited role. AccessPolicy is
// the policy the server announced in its hello and Kind is the edge's
// record; read them with ParseAccessPolicy and ParseServerKind. Both are
// the edge's statement, for display: the server enforces its own policy.
// Invited is set when the account has not joined the server and an open
// invitation it joins by signing in lists it (DirectoryEntry.JoinBySignIn).
// An edge before it sends none, and an older server's invitations get none.
type ServerInfo struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Online       bool         `json:"online"`
	Role         string       `json:"role"`
	AccessPolicy AccessPolicy `json:"access_policy"`
	Kind         ServerKind   `json:"kind"`
	Invited      bool         `json:"invited,omitempty"`
}

// ServersResponse answers GET PathServers. IdentityStale is set when the
// account's login and email are older than IdentityMaxAge and an
// invitation would list another server were they current: signing in
// again at the edge lists it. An edge before it sends none.
type ServersResponse struct {
	Servers       []ServerInfo `json:"servers"`
	IdentityStale bool         `json:"identity_stale,omitempty"`
}

// AccountSummary answers GET PathAccount: the signed-in account and what
// deleting it touches, the servers it owns and the other servers it is a
// member of. Confirm is the text the Account page asks the person to type
// to delete it.
type AccountSummary struct {
	Account AccountInfo  `json:"account"`
	Owned   []ServerInfo `json:"owned"`
	Member  []ServerInfo `json:"member"`
	Confirm string       `json:"confirm"`
}

// EdgeInfo answers GET PathEdgeInfo on the relay origin: the sign-in
// origin, the key grants are signed with and its EdgeKeyFingerprint, and
// the protocol versions the edge speaks. Retiring, set only while the
// operator marks this origin's pair retiring, is the replacement relay
// origin, with RetiringDate as in HeaderRetiring; Validate does not read
// them, and a reader checks them with ParseRetiring.
type EdgeInfo struct {
	SigninOrigin string            `json:"signin_origin"`
	Key          ed25519.PublicKey `json:"key"`
	Fingerprint  string            `json:"fingerprint"`
	Version      int               `json:"version"`
	MinVersion   int               `json:"min_version"`
	Retiring     string            `json:"retiring,omitempty"`
	RetiringDate string            `json:"retiring_date,omitempty"`
}

// RegionalInfo answers GET PathRegionalInfo on a regional relay: its
// release, its own origin, the EdgeKeyFingerprint of each key it checks
// passes against, its clock, whether it is draining, and the bytes it
// copied, both directions together, since it started. Fingerprints lists
// one or two keys in the relay's configured order; Fingerprint is the
// first, the only one relays before Fingerprints report and older readers
// read.
type RegionalInfo struct {
	Release      string    `json:"release"`
	Origin       string    `json:"origin"`
	Fingerprint  string    `json:"fingerprint"`
	Fingerprints []string  `json:"fingerprints,omitempty"`
	Time         time.Time `json:"time"`
	Draining     bool      `json:"draining"`
	RelayedBytes uint64    `json:"relayed_bytes"`
}

// ErrOtherEdgeKey is the error, wrapped, RegionalInfo.Check returns for a
// regional relay that holds none of an edge's key.
var ErrOtherEdgeKey = errors.New("other edge key")

// Check returns nil when i is the answer of a regional relay that serves
// origin, written as CanonicalOrigin writes it, checks passes against key,
// among others or alone, and is not draining, and otherwise says which of
// these is not so.
func (i RegionalInfo) Check(origin string, key ed25519.PublicKey) error {
	held := i.Fingerprints
	if len(held) == 0 {
		held = []string{i.Fingerprint}
	}
	switch want := EdgeKeyFingerprint(key); {
	case i.Draining:
		return errors.New("draining")
	case !slices.Contains(held, want):
		quoted := make([]string, len(held))
		for n, fp := range held {
			quoted[n] = strconv.Quote(fp)
		}
		return fmt.Errorf("%w: the relay holds %s, this edge's is %s", ErrOtherEdgeKey, strings.Join(quoted, " and "), want)
	case CanonicalOrigin(i.Origin) != origin:
		return fmt.Errorf("other origin: the relay serves %q", i.Origin)
	}
	return nil
}

// Validate checks that SigninOrigin is a canonical Origin, that Key is an
// Ed25519 public key whose fingerprint is Fingerprint, and that the
// versions are ordered. A valid EdgeInfo is still only what the origin
// that served it states.
func (i EdgeInfo) Validate() error {
	if o, err := Origin(i.SigninOrigin); err != nil || o != i.SigninOrigin {
		return fmt.Errorf("edgeproto: sign-in origin %q is not a canonical edge origin", i.SigninOrigin)
	}
	if len(i.Key) != ed25519.PublicKeySize {
		return fmt.Errorf("edgeproto: edge key is %d bytes, want %d", len(i.Key), ed25519.PublicKeySize)
	}
	if got := EdgeKeyFingerprint(i.Key); got != i.Fingerprint {
		return fmt.Errorf("edgeproto: edge key fingerprint is %s, the edge stated %q", got, i.Fingerprint)
	}
	if i.MinVersion < 1 || i.Version < i.MinVersion {
		return fmt.Errorf("edgeproto: edge speaks versions %d to %d", i.MinVersion, i.Version)
	}
	return nil
}

// UnmarshalJSON decodes an EdgeInfo, leaving Retiring and RetiringDate
// empty when either is present and not a string, null included: a notice
// an edge sends in a form this build does not read never fails the rest.
func (i *EdgeInfo) UnmarshalJSON(data []byte) error {
	type plain EdgeInfo
	var v struct {
		plain
		Retiring     json.RawMessage `json:"retiring"`
		RetiringDate json.RawMessage `json:"retiring_date"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*i = EdgeInfo(v.plain)
	var retiring, date string
	if optionalString(v.Retiring, &retiring) && optionalString(v.RetiringDate, &date) {
		i.Retiring, i.RetiringDate = retiring, date
	}
	return nil
}

// optionalString decodes raw into s, true when raw is absent or a
// string; null is neither.
func optionalString(raw json.RawMessage, s *string) bool {
	return raw == nil || (raw[0] == '"' && json.Unmarshal(raw, s) == nil)
}

// RequestHost is the host name r names, lowercase, without a port or a
// trailing dot: the name an edge picks the origin of a request by.
func RequestHost(r *http.Request) string {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
}

// OriginHost is the host name of origin, a canonical Origin.
func OriginHost(origin string) string {
	u, _ := url.Parse(origin) // origin is canonical
	return u.Hostname()
}
