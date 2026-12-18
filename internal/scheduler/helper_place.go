package scheduler

import (
	"fmt"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

// helperPlacing is what decides whether a subsession runs as a helper
// beside its parent, in the parent's VM, or in a VM of its own
// (engineering/vm-guest.md#helpers).
type helperPlacing struct {
	// Enabled is the server's switch.
	Enabled bool
	Parent  *domain.Run
	// Owner, Account, Harness and Mode are the subsession's, as its launch
	// chose them: the account is the one a fallback ended on.
	Owner   domain.MemberID
	Account domain.Account
	Harness string
	Mode    domain.LaunchMode
	// AgentErr is why the agent's state does not fit a shared VM
	// (helperStateOf), nil when it does.
	AgentErr error
	// Guest is what the parent's guest said of helpers, and GuestErr why it
	// could not be asked or runs none.
	Guest    guest.Info
	GuestErr error
	// Placed counts the live helpers of the parent's VM, Room how many the
	// server lets one VM hold and MaxLive the parent's live-helper limit.
	Placed  int
	Room    int
	MaxLive int
}

// placeHelper returns why the subsession takes a VM of its own, or the
// empty string when it runs beside its parent. Every reason names what a
// helper shares with its session: the VM is the only wall between two
// sessions, so a helper shares one only with the session it works for, on
// that session's own login, and only where no process of either can become
// root in the VM, which the mounts and namespaces between them do not hold
// against.
func placeHelper(p helperPlacing) string {
	parent := p.Parent
	switch {
	case !p.Enabled:
		return "helpers beside a session are off on this server"
	case parent.Machine != "":
		return "the parent's VM is on another machine"
	case parent.HomeMember() != parent.MemberID:
		return "the parent was handed to its owner and still runs on the previous owner's home"
	case p.Owner != parent.MemberID:
		return "another owner than the parent's"
	case p.Account.Member != parent.AccountMember():
		return "another account than the parent's"
	case p.Account.Login != parent.AccountLogin:
		return "another login than the parent's"
	case p.Harness != parent.Harness:
		return "another agent than the parent's, whose VM holds the parent's agent only"
	case p.Mode != domain.LaunchACP || parent.Mode != domain.LaunchACP:
		return "only an Enhanced subsession of an Enhanced session runs beside it"
	case p.AgentErr != nil:
		return p.AgentErr.Error()
	case p.GuestErr != nil:
		return p.GuestErr.Error()
	case !p.Guest.Helpers:
		return "the parent's VM runs no helpers beside its session"
	}
	if lack := slices.IndexFunc(helperNeeds(parent.Permission), func(need string) bool { return slices.Contains(p.Guest.HelperLacks, need) }); lack >= 0 {
		return fmt.Sprintf("the parent's VM gives a helper no %s", helperNeeds(parent.Permission)[lack])
	}
	switch {
	case parent.Permission != domain.PermissionIsolated:
		// Root tier has sudo, Default the sudo gate, and both run nested
		// Docker, whose daemon is root. This holds whatever the guest gives
		// a helper.
		return fmt.Sprintf("the parent's processes can become root in its VM (%s permission)", parent.Permission)
	case p.Placed >= p.Room:
		return fmt.Sprintf("the parent's VM has no room: it holds %d of %d helpers", p.Placed, p.Room)
	case p.Placed >= p.MaxLive:
		return fmt.Sprintf("the parent's VM holds the %d helpers its session may have live", p.MaxLive)
	}
	return ""
}

// helperNeeds lists what a helper under permission needs of those things a
// guest can lack for one. A session that runs nested Docker gives its
// subsession Docker too. No helper needs the live diff: the server reads
// a helper's work from the branch its park leaves.
func helperNeeds(permission domain.Permission) []string {
	if permission != domain.PermissionIsolated {
		return []string{guest.HelperLacksDocker}
	}
	return nil
}
