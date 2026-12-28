// Package hostproto is what a primary, the Cloudfield server that keeps the
// host list, and a host, a machine that runs session VMs for it, agree on:
// the version of the link between them, the SSH names a host connects
// under, the channels it opens and the code it joins with. The calls on
// the link are in hostpb.
package hostproto

import (
	"errors"
	"fmt"
	"strings"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// Version is the link protocol this build speaks and MinVersion the oldest
// it accepts from the other side.
const (
	Version    = 1
	MinVersion = 1
)

// CheckVersion refuses a peer older than MinVersion. A newer peer is
// accepted: it must speak the version the other side announced.
func CheckVersion(v int) error {
	if v < MinVersion {
		return fmt.Errorf("this machine speaks host protocol %d and the other side needs at least %d: update it", v, MinVersion)
	}
	return nil
}

// A host sends a heartbeat every HeartbeatInterval and a report every
// ReportInterval. The link is up while an answer arrived within Grace.
const (
	HeartbeatInterval = 2 * time.Second
	ReportInterval    = 5 * time.Second
	Grace             = 30 * time.Second
)

// The channel types on a host's two connections. The host opens
// ChannelControl, where the primary serves hostpb.Primary, and ChannelBulk;
// nothing is sent on ChannelBulk yet. On the control connection the host
// opens one ChannelDown, where it serves hostpb.Host, and one ChannelStream
// per connection a VM makes to the primary; the primary opens one
// ChannelGuest per connection it makes to a VM. A host opens one
// ChannelFleet, also there, per connection to the primary's fleet service.
const (
	ChannelControl = "cloudfield-host-up@1"
	ChannelBulk    = "cloudfield-host-bulk@1"
	ChannelDown    = "cloudfield-host-down@1"
	ChannelGuest   = "cloudfield-host-guest@1"
	ChannelStream  = "cloudfield-host-stream@1"
	ChannelFleet   = "cloudfield-fleet@1"
	// ChannelCopy is one HTTP connection for large downloads. A host opens
	// it on a connection that carries nothing else, so that no download
	// holds up a heartbeat or a session's stream, and only while its
	// control connection is up.
	ChannelCopy = "cloudfield-host-copy@1"
)

// StateDir is the one directory a session's state disk holds on a joined
// machine, and StateTarget where the session's VM sees it. Both sides name
// them alike, or no session is made there.
const (
	StateDir    = "var/lib/state"
	StateTarget = "/var/lib/state"
)

// UserLink is the SSH user name of a host's link connections, and
// joinUserPrefix starts the one that carries a join code. A connection
// under either name is a host's and never a member's.
const (
	UserLink       = "host"
	joinUserPrefix = "host-join:"
)

// UserKind says what an SSH user name asks for.
type UserKind int

const (
	// UserMember is every name that is not a host's.
	UserMember UserKind = iota
	// UserHostLink is a joined host connecting.
	UserHostLink
	// UserHostJoin is a new host presenting a join code.
	UserHostJoin
	// UserHostInvalid starts like a join and carries no well-formed code:
	// a host connection to refuse, not a member's.
	UserHostInvalid
)

// JoinUser returns the SSH user name that presents code, as a person typed
// it, and the server id the host pins the primary's host key to.
func JoinUser(code string) (user, serverID string, err error) {
	normalized, serverID, err := ParseJoinCode(code)
	if err != nil {
		return "", "", err
	}
	return joinUserPrefix + normalized, serverID, nil
}

// ParseUser tells a host's SSH user name from a member's, and returns the
// join code of a UserHostJoin, accepting only the exact form JoinUser
// produces. The code is a secret: never log the user name of a join.
func ParseUser(user string) (kind UserKind, code string) {
	if user == UserLink {
		return UserHostLink, ""
	}
	code, found := strings.CutPrefix(user, joinUserPrefix)
	if !found {
		return UserMember, ""
	}
	if normalized, _, err := ParseJoinCode(code); err != nil || normalized != code {
		return UserHostInvalid, ""
	}
	return UserHostJoin, code
}

// A join code is valid for JoinCodeTTL and JoinCodeAttempts attempts, as a
// claim code is.
const (
	JoinCodeTTL      = edgeproto.ClaimCodeTTL
	JoinCodeAttempts = edgeproto.ClaimCodeAttempts
)

// NewJoinCode returns a fresh join code for the primary with serverID. It
// has a claim code's shape, "<server id>-<secret>": the whole id is in the
// code so that the host can check the machine it dials is the one that
// printed it.
func NewJoinCode(serverID string) (string, error) {
	code, err := edgeproto.NewClaimCode(serverID)
	if err != nil {
		return "", fmt.Errorf("hostproto: new join code: %w", err)
	}
	return code, nil
}

// ParseJoinCode normalizes a join code as a person typed it (surrounding
// space, any case) and returns it with the server id it names.
func ParseJoinCode(code string) (normalized, serverID string, err error) {
	normalized, serverID, err = edgeproto.ParseClaimCode(code)
	if err != nil {
		return "", "", errors.New("hostproto: a join code looks like <server id>-<secret>, as `cloudfield-server host join-code` printed it")
	}
	return normalized, serverID, nil
}

// HashJoinCode is the stored form of a normalized join code.
func HashJoinCode(normalized string) string { return edgeproto.HashToken(normalized) }
