package scheduler

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/harness"
)

// HelperPlacement reports why a subsession of parent, launched for owner
// on account with the agent harnessName in mode under permission, takes a
// VM of its own, or
// the empty string when it runs beside parent as a helper in parent's VM.
// maxLive is the parent's live-helper limit. A caller that needs the answer
// to hold reads parent, and asks, under the authorization lock.
func (s *Scheduler) HelperPlacement(ctx context.Context, parent *domain.Run, owner domain.MemberID, account domain.Account, harnessName string, mode domain.LaunchMode, permission domain.Permission, maxLive int) string {
	p := helperPlacing{
		Enabled: s.cfg.Helpers != nil, Parent: parent, Owner: owner, Account: account, Harness: harnessName, Mode: mode, Permission: permission,
		Room: s.cfg.HelperRoom, MaxLive: maxLive,
	}
	p.Carried = p.Enabled && s.sandboxConfined(parent.ID)
	if !p.Enabled {
		return placeHelper(p)
	}
	profile, _, err := s.launchProfile(ctx, owner, account.Member, harnessName)
	if err == nil && profile.LoginBroker {
		err = fmt.Errorf("%w: %s signs in through the auth broker, whose socket no helper has", errHelperOwnVM, profile.Name)
	}
	if err == nil {
		// What fits a shared VM does not depend on where the home is.
		_, err = helperStateOf(profile, harness.HomeDir(""))
	}
	p.AgentErr = err
	slots, err := s.cfg.HelperSlots.LiveHelperSlots(ctx)
	if err != nil {
		return err.Error()
	}
	for _, slot := range slots {
		if slot.Host == parent.ID {
			p.Placed++
		}
	}
	p.Guest = func() (guest.Info, error) {
		// Asked under the authorization lock, which a guest that does not
		// answer must not hold.
		bounded, cancel := context.WithTimeout(ctx, helperAskLimit)
		defer cancel()
		g, guestErr := s.cfg.Helpers.HelperGuest(bounded, parent.ID)
		if guestErr != nil {
			return guest.Info{}, guestErr
		}
		return g.Ping(bounded)
	}
	return placeHelper(p)
}

const helperAskLimit = 5 * time.Second

// helperPlacing is what decides whether a subsession runs as a helper
// beside its parent, in the parent's VM, or in a VM of its own
// (engineering/vm-guest.md#helpers).
type helperPlacing struct {
	// Enabled is the server's switch.
	Enabled bool
	Parent  *domain.Run
	// Owner, Account, Harness, Mode and Permission are the subsession's, as
	// its launch chose them: the account is the one a fallback ended on.
	Owner      domain.MemberID
	Account    domain.Account
	Harness    string
	Mode       domain.LaunchMode
	Permission domain.Permission
	// Carried is whether the parent runs as a carried session, whose home
	// and network are not an ordinary session's.
	Carried bool
	// AgentErr is why the agent's state does not fit a shared VM
	// (helperStateOf), nil when it does.
	AgentErr error
	// Guest asks the parent's guest about helpers. It is asked only for a
	// subsession nothing else keeps out of the VM.
	Guest func() (guest.Info, error)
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
		return domain.HelpersOff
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
	case p.Permission != parent.Permission:
		// The host checks what leaves the VM as the parent's, and the VM's
		// user and gates are the parent's.
		return "another permission than the parent's"
	case p.Carried:
		return "the parent runs as a carried session"
	case len(parent.Extras) > 0:
		return "the parent has extra repositories, and a helper gets one tree"
	case p.AgentErr != nil:
		return p.AgentErr.Error()
	}
	info, err := p.Guest()
	switch {
	case err != nil:
		return err.Error()
	case !info.Helpers:
		return "the parent's VM runs no helpers beside its session"
	case !info.HelperKeepers:
		// The keeper of a helper's agent listens in a directory only root
		// writes, and the server reaches it there.
		return "the parent's VM gives a helper no directory that only root writes, which the keeper of its agent listens in"
	}
	if lack := slices.IndexFunc(helperNeeds(parent.Permission), func(need string) bool { return slices.Contains(info.HelperLacks, need) }); lack >= 0 {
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
