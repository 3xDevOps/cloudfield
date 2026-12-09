package edgeproto

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"golang.org/x/crypto/ssh"
)

// MaxControlMessageSize bounds one control-channel message. Readers set it
// as the WebSocket read limit.
const MaxControlMessageSize = 1 << 20

// MaxDirectoryEntries bounds one directory message.
const MaxDirectoryEntries = 1000

const maxHostKeySize = 16 << 10

// ErrUnknownMessage wraps the error DecodeControl returns for a message type
// this build does not know. A reader may skip such a message: a newer peer
// sent it.
var ErrUnknownMessage = errors.New("unknown control message type")

// Message is one control-channel message. The concrete types below are the
// only implementations; DecodeControl returns them as values.
type Message interface {
	controlType() string
	validate() error
}

// Server states in Ready.
const (
	StateUnclaimed = "unclaimed"
	StateClaimed   = "claimed"
)

// Challenge (edge to server) opens the control channel. Origin is the
// edge's canonical relay origin; the server signs the origin it dialed
// instead.
type Challenge struct {
	Version int    `json:"version"`
	Nonce   []byte `json:"nonce"`
	Origin  string `json:"origin"`
}

// Hello (server to edge) answers the challenge. HostKey is the SSH wire
// form of the host public key; Signature is SignEnrollment's result.
// Version is the lower of Version and the challenge's version.
// AccessPolicy is the server's policy, read with ParseAccessPolicy; the
// signature does not cover it, and the edge only reports it. A server
// announces a changed policy by enrolling again. NoticeNonce, NonceSize
// random bytes the server draws for each enrollment, is what the edge
// signs Ready.Notices for; an edge that does not know it, or gets
// another size, signs none. SignFrames asks the edge to send the Ready and
// every later message in a SignFrame envelope, numbered from 0, signed for
// NoticeNonce and Version; an edge that does not know it, or gets a
// NoticeNonce of another size, sends them plain.
type Hello struct {
	Version      int           `json:"version"`
	HostKey      []byte        `json:"host_key"`
	Signature    []byte        `json:"signature"`
	AgentVersion string        `json:"agent_version"`
	Name         string        `json:"name"`
	AccessPolicy AccessPolicy  `json:"access_policy"`
	NoticeNonce  OptionalBytes `json:"notice_nonce,omitempty"`
	SignFrames   bool          `json:"sign_frames,omitempty"`
}

// PublicKey parses HostKey.
func (h Hello) PublicKey() (ssh.PublicKey, error) {
	key, err := ssh.ParsePublicKey(h.HostKey)
	if err != nil {
		return nil, fmt.Errorf("edgeproto: parse host key: %w", err)
	}
	return key, nil
}

// Ready (edge to server) confirms enrollment. EdgeKey is the key grants are
// signed with; the server pins it. RelayOrigins, sent only by an edge that
// serves more than one relay origin, lists every one of them, the origin
// the server enrolled at among them. A server that does not know the
// member ignores it. ConfirmsClaims states that the edge answers a Claimed
// with Confirm set. Notices holds a Notice for each retiring or retired
// relay origin, and NoticesSignature is SignNotices' over them, sent only
// to a server whose hello had a NoticeNonce; a server that does not know
// the members ignores them. RegionalRelays lists the regional relays of
// the edge, each written as CanonicalOrigin writes it, for the server to
// choose from with Home; a server that does not know the member ignores
// it. SignFrames asks the server to send every later message in a
// SignServerFrame envelope, numbered from 0, signed for the Challenge's
// nonce, the transcript of this connection and the hello's Version; a
// server that does not know it sends them plain.
type Ready struct {
	ServerID         string            `json:"server_id"`
	State            string            `json:"state"`
	EdgeKey          ed25519.PublicKey `json:"edge_key"`
	RelayOrigins     []string          `json:"relay_origins,omitempty"`
	Notices          Notices           `json:"notices,omitzero"`
	NoticesSignature OptionalBytes     `json:"notices_signature,omitempty"`
	RegionalRelays   []string          `json:"regional_relays,omitempty"`
	ConfirmsClaims   bool              `json:"confirms_claims,omitempty"`
	SignFrames       bool              `json:"sign_frames,omitempty"`
}

// MaxRelayOrigins bounds the relay origins an edge serves, and the
// entries of Ready.RelayOrigins a server keeps.
const MaxRelayOrigins = 16

// Open (edge to server) asks the server to attach a data socket for one
// client connection, with Ticket as the bearer token of the data socket
// dial, and a grant of the same Kind; a KindHTTP open has no grant, and
// is sent only to a server at VersionHTTP or later. ClientAddr is
// edge-asserted, for logs and rate limits only, never for
// authentication; an http open, which carries requests of many clients,
// has none. RegionalRelay and RegionalPass are set together, on a KindSSH
// open to a server at VersionRegionalRelay or later: the server then
// attaches the connection at that regional relay, written as
// CanonicalOrigin writes it, with RegionalPass, its SideServer
// RegionalPass, instead of dialing the data socket.
type Open struct {
	ConnID        string `json:"conn_id"`
	Ticket        string `json:"ticket"`
	Kind          string `json:"kind"`
	Grant         string `json:"grant,omitempty"`
	ClientAddr    string `json:"client_addr,omitempty"`
	RegionalRelay string `json:"regional_relay,omitempty"`
	RegionalPass  string `json:"regional_pass,omitempty"`
}

// OpenResult (server to edge) answers every open. An empty Error means the
// server is dialing the data socket; otherwise the edge refuses the client
// with Error.
type OpenResult struct {
	ConnID string `json:"conn_id"`
	Error  string `json:"error,omitempty"`
}

// Claimed (server to edge) states that the claim connection ConnID
// presented the server's claim code, and that Owner, the account of that
// connection's grant, is now the server's owner. The edge records Owner
// only when it opened ConnID as a claim for that account. Confirm, sent
// only to an edge whose Ready had ConfirmsClaims, asks the edge to answer
// with a ClaimResult; the server keeps its claim code until then.
type Claimed struct {
	ConnID  string    `json:"conn_id"`
	Owner   Principal `json:"owner"`
	Confirm bool      `json:"confirm,omitempty"`
}

// ClaimResult (edge to server) answers a Claimed with Confirm set and the
// same ConnID and Owner. An empty Error means the edge holds Owner as the
// server's owner; otherwise the edge refused the report for good, and
// Error says why.
type ClaimResult struct {
	ConnID string    `json:"conn_id"`
	Owner  Principal `json:"owner"`
	Error  string    `json:"error,omitempty"`
}

// OwnerTransferred (server to edge) states that an admin transferred the
// server's ownership to Owner, or, sent at enrollment, repeats the
// server's owner. ID, from NewConnID, names this report.
type OwnerTransferred struct {
	ID    string    `json:"id"`
	Owner Principal `json:"owner"`
}

// OwnerTransferResult (edge to server) answers the OwnerTransferred with
// the same ID. An empty Error means the edge recorded Owner; otherwise the
// edge kept the owner it had, and Error says why.
type OwnerTransferResult struct {
	ID    string    `json:"id"`
	Owner Principal `json:"owner"`
	Error string    `json:"error,omitempty"`
}

// Ownerless (server to edge) states that the server has no owner. It stays
// enrolled; a new claim code from its host gives it one again.
type Ownerless struct{}

// Directory (server to edge) is the full list of members and live
// invitations. Each message replaces the previous one.
type Directory struct {
	Entries []DirectoryEntry `json:"entries"`
}

// DeviceRevoked (edge to server) reports a revoked device token; the server
// closes that device's relayed connections. DeviceKey, the device's key as
// Grant.DeviceKey writes it, RevokedAt, the edge's time of the
// revocation, and Account, the account the device signed in with, are set
// together, only to a server at VersionDeviceSignOut or later: the server
// then also signs its device with that key, if it was registered through
// Account, out of its direct connections until a grant issued after
// RevokedAt admits it, and answers DeviceSignOutApplied.
type DeviceRevoked struct {
	DeviceID  string    `json:"device_id"`
	DeviceKey string    `json:"device_key,omitempty"`
	RevokedAt time.Time `json:"revoked_at,omitzero"`
	Account   Account   `json:"account,omitzero"`
}

// DeviceSignOutApplied (server to edge) answers a DeviceRevoked with a
// DeviceKey once the server stored the sign-out, or holds no device with
// that key, naming the RevokedAt it applied. The edge sends the
// revocation again at each enrollment until this answer arrives for it or
// a later sign-out of the key.
type DeviceSignOutApplied struct {
	DeviceKey string    `json:"device_key"`
	RevokedAt time.Time `json:"revoked_at"`
}

// AccountDeleted (edge to server) reports that the account Provider and
// Subject was deleted at the edge. The server removes that identity and
// its edge devices, and nothing else.
type AccountDeleted struct {
	Provider string `json:"provider"`
	Subject  string `json:"subject"`
}

// AccountDeletionApplied (server to edge) answers AccountDeleted once the
// server removed that identity and its edge devices, or holds no such
// identity. The edge sends the deletion again at each enrollment until
// this answer arrives.
type AccountDeletionApplied struct {
	Provider string `json:"provider"`
	Subject  string `json:"subject"`
}

// Unenroll, from the edge, reports that the owner removed the server at the
// edge; from the server, that its operator ran `aether-server edge leave`.
// The receiver forgets the enrollment and the control channel closes.
type Unenroll struct{}

// Close reasons, or their beginnings, of a server's control connection
// that tell the server's leave whether the edge removed the server. With
// status 1000 every reason but CloseReplaced and CloseForgetFailed is an
// applied leave; with status 1008, CloseUnenrolled is a server the edge
// had already removed, and every other reason a server the edge kept;
// CloseLeaveRefused begins the edge's refusal of a leave on a connection
// whose messages are not signed.
const (
	CloseUnenrolled   = "server is no longer enrolled at this edge"
	CloseReplaced     = "replaced by a newer connection of this server"
	CloseForgetFailed = "relay: forget server "
	CloseLeaveRefused = "leave refused: "
)

// Drain (edge to server) announces a clean edge stop. The server
// reconnects after its backoff or, when longer, RetryAfterMS plus a random
// part of JitterMS, in milliseconds. Both fields were added within protocol version 1: a server that does not
// know them ignores them, and one that does clamps them to [0,
// ReconnectMaxBackoff].
type Drain struct {
	RetryAfterMS int64 `json:"retry_after_ms,omitempty"`
	JitterMS     int64 `json:"jitter_ms,omitempty"`
}

// Home (server to edge) names the regional relay, among those Ready
// listed, that answered the server fastest, or none when the edge itself
// did. The server sends one after each measurement. The edge takes a relay
// it does not list as none, and an edge that does not know the message
// skips it.
type Home struct {
	RegionalRelay string `json:"regional_relay,omitempty"`
}

// ConnClosed (server to edge) reports that the connection ConnID, which an
// Open had the server attach at a regional relay, ended. Error is why the
// server could not attach it, empty for a connection that ended later. A
// server sends it on a control connection at VersionRegionalRelay or
// later; the edge ignores one for a connection it does not hold at a
// regional relay for that server.
type ConnClosed struct {
	ConnID string `json:"conn_id"`
	Error  string `json:"error,omitempty"`
}

// CloseConn (edge to server) has the server close the connection ConnID
// it attached at a regional relay. The server ignores one it does not
// hold. Sent only to a server at VersionRegionalRelay or later.
type CloseConn struct {
	ConnID string `json:"conn_id"`
}

// Carried (edge to server) lists the connections the edge holds for the
// server at regional relays. The edge sends it once, right after Ready, to
// a server at VersionRegionalRelay or later. The server closes every
// connection it attached at a regional relay that Conns does not list,
// and answers ConnClosed for each it lists that the server does not hold.
type Carried struct {
	Conns []CarriedConn `json:"conns"`
}

// CarriedConn is one connection in Carried.
type CarriedConn struct {
	ConnID string `json:"conn_id"`
}

// Signing (server to edge), sent only in a SignServerFrame envelope,
// states that the server's start is committed and that it signs its
// control messages to this edge from now on. The edge records it and then
// refuses a control connection from the server whose messages are not
// signed. An edge that does not know the message skips it.
type Signing struct{}

// Ping and Pong keep the control channel alive: see PingInterval and
// ControlIdleTimeout.
type (
	Ping struct{}
	Pong struct{}
)

func (Challenge) controlType() string              { return "challenge" }
func (Hello) controlType() string                  { return "hello" }
func (Ready) controlType() string                  { return "ready" }
func (Open) controlType() string                   { return "open" }
func (OpenResult) controlType() string             { return "open_result" }
func (Claimed) controlType() string                { return "claimed" }
func (ClaimResult) controlType() string            { return "claim_result" }
func (OwnerTransferred) controlType() string       { return "owner_transferred" }
func (OwnerTransferResult) controlType() string    { return "owner_transfer_result" }
func (Ownerless) controlType() string              { return "ownerless" }
func (Directory) controlType() string              { return "directory" }
func (DeviceRevoked) controlType() string          { return "device_revoked" }
func (DeviceSignOutApplied) controlType() string   { return "device_sign_out_applied" }
func (AccountDeleted) controlType() string         { return "account_deleted" }
func (AccountDeletionApplied) controlType() string { return "account_deletion_applied" }
func (Unenroll) controlType() string               { return "unenroll" }
func (Drain) controlType() string                  { return "drain" }
func (Home) controlType() string                   { return "home" }
func (ConnClosed) controlType() string             { return "conn_closed" }
func (CloseConn) controlType() string              { return "close_conn" }
func (Carried) controlType() string                { return "carried" }
func (Signing) controlType() string                { return "signing" }
func (Ping) controlType() string                   { return "ping" }
func (Pong) controlType() string                   { return "pong" }

func (m Challenge) validate() error {
	if len(m.Nonce) != NonceSize {
		return fmt.Errorf("nonce is %d bytes, want %d", len(m.Nonce), NonceSize)
	}
	if o, err := Origin(m.Origin); err != nil || o != m.Origin {
		return fmt.Errorf("origin %q is not a canonical edge origin", m.Origin)
	}
	return nil
}

func (m Hello) validate() error {
	if len(m.HostKey) > maxHostKeySize || len(m.Signature) > maxHostKeySize {
		return errors.New("host key or signature too large")
	}
	key, err := m.PublicKey()
	if err != nil {
		return err
	}
	if _, ok := key.(*ssh.Certificate); ok {
		return errors.New("host key is a certificate")
	}
	if !validText(m.AgentVersion, maxIDText) || !validText(m.Name, maxIDText) {
		return errors.New("agent version or name is too long or has control characters")
	}
	_, err = ParseAccessPolicy(string(m.AccessPolicy))
	return err
}

func (m Ready) validate() error {
	switch {
	case !ValidServerID(m.ServerID):
		return fmt.Errorf("invalid server id %q", m.ServerID)
	case m.State != StateUnclaimed && m.State != StateClaimed:
		return fmt.Errorf("unknown server state %q", m.State)
	case len(m.EdgeKey) != ed25519.PublicKeySize:
		return fmt.Errorf("edge key is %d bytes, want %d", len(m.EdgeKey), ed25519.PublicKeySize)
	}
	return nil
}

// usableOrigins keeps the canonical origins of list, MaxRelayOrigins at
// most. A list the server cannot use never refuses the ready it came in:
// a later edge may send more origins, or forms this build does not
// accept. It is nil only for a list that names nothing, and empty, not
// nil, for one that names only origins it cannot use.
func usableOrigins(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	out := []string{}
	for _, o := range list {
		if c, err := Origin(o); err == nil && c == o && len(out) < MaxRelayOrigins {
			out = append(out, o)
		}
	}
	return out
}

// usableRegionalRelays keeps the entries of list that are origins written
// as CanonicalOrigin writes them, MaxRegionalRelays at most, so that, as
// with usableOrigins, a list from a later edge never refuses the ready.
func usableRegionalRelays(list []string) []string {
	var out []string
	for _, o := range list {
		if _, err := Origin(o); err == nil && CanonicalOrigin(o) == o && len(out) < MaxRegionalRelays {
			out = append(out, o)
		}
	}
	return out
}

func (m Open) validate() error {
	switch {
	case !ValidConnID(m.ConnID):
		return fmt.Errorf("invalid conn id %q", m.ConnID)
	case !ValidToken(m.Ticket):
		return errors.New("invalid ticket")
	case m.Kind == KindHTTP:
		if m.Grant != "" {
			return errors.New("an http open carries no grant")
		}
	case m.Kind != KindSSH && m.Kind != KindClaim:
		return fmt.Errorf("unknown open kind %q", m.Kind)
	case m.Grant == "" || len(m.Grant) > MaxGrantSize:
		return errors.New("open needs a grant")
	}
	if m.ClientAddr != "" {
		if _, err := netip.ParseAddrPort(m.ClientAddr); err != nil {
			return fmt.Errorf("client address: %w", err)
		}
	}
	if m.RegionalRelay == "" && m.RegionalPass == "" {
		return nil
	}
	_, err := Origin(m.RegionalRelay)
	switch {
	case m.Kind != KindSSH:
		return fmt.Errorf("a %s open names a regional relay", m.Kind)
	case err != nil || CanonicalOrigin(m.RegionalRelay) != m.RegionalRelay:
		return fmt.Errorf("regional relay %q is not a canonical origin", m.RegionalRelay)
	case m.RegionalPass == "" || len(m.RegionalPass) > MaxGrantSize:
		return errors.New("an open that names a regional relay needs a regional pass")
	}
	return nil
}

func (m OpenResult) validate() error {
	return validateReply(m.ConnID, m.Error)
}

func (m Claimed) validate() error {
	if !ValidConnID(m.ConnID) {
		return fmt.Errorf("invalid conn id %q", m.ConnID)
	}
	if m.Owner.Type != PrincipalAccount {
		return fmt.Errorf("a claim makes an account the owner, not a %q", m.Owner.Type)
	}
	return m.Owner.Validate()
}

func (m ClaimResult) validate() error {
	if err := validateReply(m.ConnID, m.Error); err != nil {
		return err
	}
	return Claimed{ConnID: m.ConnID, Owner: m.Owner}.validate()
}

func (m OwnerTransferred) validate() error {
	if !ValidConnID(m.ID) {
		return fmt.Errorf("invalid id %q", m.ID)
	}
	return m.Owner.Validate()
}

func (m OwnerTransferResult) validate() error {
	if err := validateReply(m.ID, m.Error); err != nil {
		return err
	}
	return m.Owner.Validate()
}

func (m Directory) validate() error {
	if len(m.Entries) > MaxDirectoryEntries {
		return fmt.Errorf("directory has %d entries, limit %d", len(m.Entries), MaxDirectoryEntries)
	}
	for i, e := range m.Entries {
		if err := e.Validate(); err != nil {
			return fmt.Errorf("entry %d: %w", i, err)
		}
	}
	return nil
}

func (m DeviceRevoked) validate() error {
	if !validRequiredText(m.DeviceID, maxIDText) {
		return errors.New("invalid device id")
	}
	noAccount := m.Account == (Account{})
	if m.DeviceKey == "" && m.RevokedAt.IsZero() && noAccount {
		return nil
	}
	if m.DeviceKey == "" || m.RevokedAt.IsZero() || noAccount {
		return errors.New("a device key, a revocation time and an account are set together")
	}
	if err := validRevokedAt(m.RevokedAt); err != nil {
		return err
	}
	if err := m.Account.Validate(); err != nil {
		return err
	}
	_, err := ParseDeviceKey(m.DeviceKey)
	return err
}

func (m DeviceSignOutApplied) validate() error {
	if err := validRevokedAt(m.RevokedAt); err != nil {
		return err
	}
	_, err := ParseDeviceKey(m.DeviceKey)
	return err
}

// validRevokedAt refuses a revocation time that is unset or that Unix
// nanoseconds, as both sides store it, cannot hold.
func validRevokedAt(at time.Time) error {
	if at.IsZero() {
		return errors.New("no revocation time")
	}
	if at.Before(time.Unix(0, 0)) || !time.Unix(0, at.UnixNano()).Equal(at) {
		return fmt.Errorf("revocation time %s is before 1970 or after 2262", at.UTC().Format(time.RFC3339))
	}
	return nil
}

func (m AccountDeleted) validate() error {
	if !validRequiredText(m.Subject, maxShortText) {
		return errors.New("an account is named by a provider and a subject")
	}
	return CheckProvider(m.Provider)
}

func (m AccountDeletionApplied) validate() error {
	return AccountDeleted(m).validate()
}

func (Ownerless) validate() error { return nil }
func (Unenroll) validate() error  { return nil }
func (Drain) validate() error     { return nil }
func (Signing) validate() error   { return nil }
func (Ping) validate() error      { return nil }
func (Pong) validate() error      { return nil }

func (m ConnClosed) validate() error {
	return validateReply(m.ConnID, m.Error)
}

func (m CloseConn) validate() error {
	if !ValidConnID(m.ConnID) {
		return fmt.Errorf("invalid conn id %q", m.ConnID)
	}
	return nil
}

func (m Carried) validate() error {
	for _, c := range m.Conns {
		if !ValidConnID(c.ConnID) {
			return fmt.Errorf("invalid conn id %q", c.ConnID)
		}
	}
	return nil
}

// A Home naming what the edge does not list counts as none there, so no
// value ends the control channel.
func (Home) validate() error { return nil }

func validateReply(id, errText string) error {
	if !ValidConnID(id) {
		return fmt.Errorf("invalid id %q", id)
	}
	if !validText(errText, maxErrorText) {
		return errors.New("error text is too long or has control characters")
	}
	return nil
}

// EncodeControl validates m and encodes it as one JSON object whose
// "type" member names the message.
func EncodeControl(m Message) ([]byte, error) {
	t := m.controlType()
	if err := m.validate(); err != nil {
		return nil, fmt.Errorf("edgeproto: encode %s: %w", t, err)
	}
	body, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("edgeproto: encode %s: %w", t, err)
	}
	out := make([]byte, 0, len(body)+len(t)+11)
	out = append(out, `{"type":"`...)
	out = append(out, t...)
	out = append(out, '"')
	if len(body) > len("{}") {
		out = append(out, ',')
	}
	out = append(out, body[1:]...)
	if len(out) > MaxControlMessageSize {
		return nil, fmt.Errorf("edgeproto: %s message is %d bytes, limit %d", t, len(out), MaxControlMessageSize)
	}
	return out, nil
}

// DecodeControl decodes and validates one control message.
func DecodeControl(data []byte) (Message, error) {
	if len(data) > MaxControlMessageSize {
		return nil, fmt.Errorf("edgeproto: control message is %d bytes, limit %d", len(data), MaxControlMessageSize)
	}
	var env struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("edgeproto: decode control message: %w", err)
	}
	switch env.Type {
	case "challenge":
		return decodeAs[Challenge](data)
	case "hello":
		return decodeAs[Hello](data)
	case "ready":
		m, err := decodeAs[Ready](data)
		if err != nil {
			return nil, err
		}
		r := m.(Ready)
		r.RelayOrigins = usableOrigins(r.RelayOrigins)
		r.RegionalRelays = usableRegionalRelays(r.RegionalRelays)
		return r, nil
	case "open":
		return decodeAs[Open](data)
	case "open_result":
		return decodeAs[OpenResult](data)
	case "claimed":
		return decodeAs[Claimed](data)
	case "claim_result":
		return decodeAs[ClaimResult](data)
	case "owner_transferred":
		return decodeAs[OwnerTransferred](data)
	case "owner_transfer_result":
		return decodeAs[OwnerTransferResult](data)
	case "ownerless":
		return decodeAs[Ownerless](data)
	case "directory":
		return decodeAs[Directory](data)
	case "device_revoked":
		return decodeAs[DeviceRevoked](data)
	case "device_sign_out_applied":
		return decodeAs[DeviceSignOutApplied](data)
	case "account_deleted":
		return decodeAs[AccountDeleted](data)
	case "account_deletion_applied":
		return decodeAs[AccountDeletionApplied](data)
	case "unenroll":
		return decodeAs[Unenroll](data)
	case "drain":
		return decodeAs[Drain](data)
	case "home":
		return decodeAs[Home](data)
	case "conn_closed":
		return decodeAs[ConnClosed](data)
	case "close_conn":
		return decodeAs[CloseConn](data)
	case "carried":
		return decodeAs[Carried](data)
	case "signing":
		return decodeAs[Signing](data)
	case "ping":
		return decodeAs[Ping](data)
	case "pong":
		return decodeAs[Pong](data)
	}
	return nil, fmt.Errorf("edgeproto: %w %q", ErrUnknownMessage, env.Type)
}

func decodeAs[T Message](data []byte) (Message, error) {
	var m T
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("edgeproto: decode %s: %w", m.controlType(), err)
	}
	if err := m.validate(); err != nil {
		return nil, fmt.Errorf("edgeproto: invalid %s: %w", m.controlType(), err)
	}
	return m, nil
}
