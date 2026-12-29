package domain

import (
	"regexp"
	"strings"
	"time"
)

// HostID identifies a Host.
type HostID string

var machineIDName = regexp.MustCompile(`^host-[0-9a-hjkmnp-tv-z]{10}$`)

// ReservedMachineName keeps a machine name distinct from a launch choice
// and from the IDs printed in commands, even after a machine is removed.
func ReservedMachineName(name string) bool {
	name = strings.ToLower(name)
	return name == "server" || name == "main machine" || name == "automatic" || machineIDName.MatchString(name)
}

// HostMode says what the primary, the Cloudfield server that keeps the
// host list, sends a host.
type HostMode string

const (
	// HostJoined is a host nobody has turned on yet: it gets nothing.
	HostJoined HostMode = "joined"
	// HostNamed takes a session only when the launch names it.
	HostNamed HostMode = "named"
	// HostOn may be chosen by placement.
	HostOn HostMode = "on"
	// HostOff keeps its session VMs and takes no new session.
	HostOff HostMode = "off"
)

func (m HostMode) Valid() bool {
	switch m {
	case HostJoined, HostNamed, HostOn, HostOff:
		return true
	}
	return false
}

// Host is a machine that runs session VMs for a primary. It has no
// database, members or dashboard of its own.
type Host struct {
	ID   HostID
	Name string
	// PublicKey is the key the host authenticates with, in the canonical
	// form a member's key is stored in.
	PublicKey string
	Mode      HostMode
	// SessionCap is the most sessions the host may hold; 0 is no limit.
	SessionCap int
	JoinedAt   time.Time
	JoinedAddr string
	// EnabledBy and EnabledAt are the member who first moved the host out
	// of HostJoined, and when; EnabledBy is empty when the machine
	// administrator did.
	EnabledBy MemberID
	EnabledAt *time.Time
	// Release and Protocol are what the host said when it last connected.
	Release  string
	Protocol int
	// LastSeenAt is the last heartbeat the primary answered, written at
	// most once a minute; LastAddr is the address the host last connected
	// from.
	LastSeenAt *time.Time
	LastAddr   string
	// RemovedAt is set on a removed host. Its row stays so that its key
	// stays refused.
	RemovedAt *time.Time
	LostAt    *time.Time
}

// HostChange is what a super admin sets on a host; a nil field stays.
type HostChange struct {
	Name       *string
	Mode       *HostMode
	SessionCap *int
}
