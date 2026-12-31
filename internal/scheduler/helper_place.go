package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// HelperPlacement reports why a subsession of parent, launched for owner
// on account with the agent harnessName in mode under permission, takes a
// VM of its own, or
// the empty string when it runs beside parent as a helper in parent's VM.
// maxLive is the parent's live-helper limit. A caller that needs the answer
// to hold reads parent, and asks, under the authorization lock.
func (s *Scheduler) HelperPlacement(ctx context.Context, parent *domain.Run, owner domain.MemberID, account domain.Account, harnessName string, mode domain.LaunchMode, permission domain.Permission, maxLive int) string {
	p := helperPlacing{
		Enabled: s.cfg.PlaceHelpers && s.cfg.Helpers != nil, Parent: parent, Owner: owner, Account: account, Harness: harnessName, Mode: mode, Permission: permission,
		Room: s.cfg.HelperRoom, MaxLive: maxLive,
	}
	p.Carried = p.Enabled && s.sandboxConfined(parent.ID)
	if !p.Enabled {
		return placeHelper(p)
	}
	profile, _, err := s.launchProfile(ctx, owner, account.Member, harnessName)
	if err == nil {
		// The runtime is asked with the variables the start builds from
		// the subsession's workspace, which is its parent's.
		var ws *domain.Workspace
		var secrets, env map[string]string
		if ws, err = s.cfg.Store.GetWorkspace(ctx, parent.WorkspaceID); err == nil {
			ws, secrets, err = s.workspaceEnvironment(ctx, ws)
		}
		if err == nil {
			env, err = explicitEnvironment(profile, ws, secrets)
		}
		if err != nil {
			return err.Error()
		}
		p.ValuesErr = s.cfg.Helpers.HelperValues(parent.ID, runtime.EnvList(env), slices.DeleteFunc(slices.Sorted(maps.Keys(secrets)), ServerSets))
	}
	if err == nil && profile.LoginBroker {
		err = fmt.Errorf("%w: %s signs in through the auth broker, whose socket no helper has", errHelperOwnVM, profile.Name)
	}
	if err == nil {
		// What fits a shared VM does not depend on where the home is.
		var state helperState
		state, err = helperStateOf(profile, harness.HomeDir(""))
		p.Shown = len(state.Shown) > 0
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

// runsHelpersLocked reports a session whose VM answers and is not on its
// way out, so a helper can start or go on beside it. The caller holds
// Scheduler.mu.
func (e *supervised) runsHelpersLocked() bool {
	return e.containerID != "" && !e.gone && !e.paused && !e.asleep() && e.resizing == nil && !e.endingLocked() &&
		(e.status == domain.RunRunning || e.status == domain.RunNeedsAttention)
}

// lockBeside takes entry's lifecycle lock for a pause or a resume and
// returns the context for what is done under it and what lets it go. For a
// helper it takes the lock of the session the helper runs beside first, as
// a publish does, and holds both. The session's lock is held while the
// helper's is waited for, and a publish keeps the helper's until its
// commit is received, so that wait has a publish's limit; and it is held
// for all that follows, so the context it returns for a helper ends at
// helperPauseLimit.
func (s *Scheduler) lockBeside(ctx context.Context, entry *supervised) (context.Context, func(), error) {
	s.mu.Lock()
	var host *supervised
	if entry.helper != nil {
		host = s.runs[entry.helper.host]
	}
	s.mu.Unlock()
	if host == nil {
		if err := entry.lockLifecycle(ctx); err != nil {
			return ctx, nil, err
		}
		return ctx, entry.lifecycleMu.Unlock, nil
	}
	if err := lockPair(ctx, host, entry); err != nil {
		return ctx, nil, err
	}
	limited, cancel := context.WithTimeout(ctx, helperPauseLimit)
	return limited, func() {
		cancel()
		entry.lifecycleMu.Unlock()
		host.lifecycleMu.Unlock()
	}, nil
}

// lockPair takes the lifecycle lock of host, a session, and then that of
// entry, a helper beside it, and holds both. The wait for entry's has a
// publish's limit, since host's is held meanwhile.
func lockPair(ctx context.Context, host, entry *supervised) error {
	if err := host.lockLifecycle(ctx); err != nil {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, defaultHelperLimits.Reach)
	err := entry.lifecycleMu.LockContext(wait)
	cancel()
	if err == nil {
		return nil
	}
	host.lifecycleMu.Unlock()
	if ctx.Err() == nil {
		return fmt.Errorf("another operation on subsession %s, as a publish whose commit is still being received, did not finish in %s: ask again", entry.runID, defaultHelperLimits.Reach)
	}
	return fmt.Errorf("wait for another operation on subsession %s to finish: %w", entry.runID, err)
}

// helperPauseLimit bounds what a pause or a resume of a helper does under
// the lifecycle lock of the helper's session: the time an end gives the
// guest to be reached and to answer a thaw.
var helperPauseLimit = defaultHelperLimits.Reach + defaultHelperLimits.Thaw

// hostPausedLocked refuses a pause or a resume of entry's helper while the
// session it runs beside is paused: the whole VM stands still then, and
// that session's resume leaves each helper as its own pause had it. The
// caller holds Scheduler.mu.
func (s *Scheduler) hostPausedLocked(entry *supervised) error {
	if entry.helper == nil {
		return nil
	}
	host := s.runs[entry.helper.host]
	if host == nil || !host.paused {
		return nil
	}
	if held := s.heldLocked(host.runID); held != nil {
		return fmt.Errorf("%w: session %s, which this subsession runs beside, is paused: %s", ErrInvalidTransition, host.runID, held.Error())
	}
	return fmt.Errorf("%w: session %s, which this subsession runs beside, is paused: resume that session first", ErrInvalidTransition, host.runID)
}

// StandsStill reports run paused, or a helper whose session's VM is frozen
// with the helper in it. The helper's own record reads as it did: its
// session's resume runs it on.
func (s *Scheduler) StandsStill(run domain.RunID) bool {
	if s.Paused(run) {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil || entry.helper == nil {
		return false
	}
	host := s.runs[entry.helper.host]
	return host != nil && host.pausedAwake()
}

// sharesVMLocked reports a session with a helper beside it, or with a
// launch that holds a place for one. The caller holds Scheduler.mu.
func (e *supervised) sharesVMLocked() bool { return len(e.helpers) > 0 || e.helperHolds > 0 }

// holdHelperLocked records run as a helper beside e. The caller holds
// Scheduler.mu.
func (e *supervised) holdHelperLocked(run domain.RunID) {
	if e.helpers == nil {
		e.helpers = map[domain.RunID]struct{}{}
	}
	e.helpers[run] = struct{}{}
}

// readLeftHelpers reads which runs the stored places name beside each
// session, before recovery installs any: a session is a host, with what
// that refuses, from the moment it is there. It returns those places.
func (s *Scheduler) readLeftHelpers(ctx context.Context) ([]*store.HelperSlot, error) {
	if s.cfg.HelperSlots == nil {
		return nil, nil
	}
	slots, err := s.cfg.HelperSlots.LiveHelperSlots(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the subsessions beside sessions: %w", err)
	}
	left := map[domain.RunID][]domain.RunID{}
	for _, slot := range slots {
		left[slot.Host] = append(left[slot.Host], slot.Run)
	}
	s.mu.Lock()
	s.leftHelpers = left
	s.mu.Unlock()
	return slots, nil
}

// endLeftStarts ends each place among left, the ones read before recovery
// installed the sessions, whose start did not finish. The stored row alone
// says so, whatever became of its run: a server that stops before this ran
// ends the place at its next start. A place whose start did finish is
// closed where nothing is left to end it (closeLostPlace).
func (s *Scheduler) endLeftStarts(ctx context.Context, left []*store.HelperSlot) {
	for _, was := range left {
		slot, err := s.cfg.HelperSlots.GetHelperSlot(ctx, was.Run)
		if err == nil && slot.Incarnation == was.Incarnation && (slot.State == store.HelperPlaced || slot.State == store.HelperEnding) {
			s.closeLostPlace(ctx, slot)
			continue
		}
		if err == nil && (slot.Incarnation != was.Incarnation || slot.State != store.HelperStarting) {
			continue
		}
		if err == nil {
			err = s.endHelperOfEnded(ctx, was.Run)
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			slog.Warn("scheduler: recovery: end a subsession's place whose start did not finish", "run", was.Run, "session", was.Host, "error", err)
		}
	}
}

// closeLostPlace closes slot's life of a place once recovery took up
// neither its session nor its subsession and the session has ended: no end
// is pending that would close it, and the VM the helper was in runs no
// more, so what the helper had not parked went with it. A place it cannot
// tell that of stays, as does one whose session's VM the runtime still
// knows: recovery takes up that session's end, which closes it.
func (s *Scheduler) closeLostPlace(ctx context.Context, slot *store.HelperSlot) {
	s.mu.Lock()
	held := s.runs[slot.Host] != nil || s.runs[slot.Run] != nil
	s.mu.Unlock()
	if held {
		return
	}
	host, err := s.cfg.Store.GetRun(ctx, slot.Host)
	if err == nil && (!host.Status.Terminal() || elsewhere(host)) {
		return
	}
	if err == nil {
		// An ended session may still have a VM the runtime knows, and the
		// helper in it.
		if _, findErr := s.cfg.Runtime.FindByCreationKey(ctx, string(slot.Host)); !errors.Is(findErr, runtime.ErrNotFound) {
			return
		}
	}
	var ended helperEnded
	var up bool
	if err == nil {
		ended, up, err = s.endHelperWhere(ctx, slot.Run, "", false, false, false, nil)
	}
	if err != nil {
		slog.Warn("scheduler: recovery: close a subsession's place whose session has ended", "run", slot.Run, "session", slot.Host, "error", err)
		return
	}
	s.publishAgentNote(ctx, host.WorkspaceID, slot.Run, "", helperEndNote(slot.Host, ended, up))
}

// placeBesideLocked refuses to open again a run that still has a place
// beside its session: opened in a sandbox of its own, it would leave the
// helper in that session's VM with a run that no longer ends it.
func (s *Scheduler) placeBesideLocked(ctx context.Context, run domain.RunID) error {
	if s.cfg.HelperSlots == nil {
		return nil
	}
	slot, err := s.cfg.HelperSlots.GetHelperSlot(ctx, run)
	if errors.Is(err, store.ErrNotFound) || err == nil && slot.State == store.HelperRemoved {
		return nil
	}
	if err != nil {
		return fmt.Errorf("scheduler: resume: read the place of subsession %s beside its session: %w", run, err)
	}
	return fmt.Errorf("%w: subsession %s still has a place in the VM of session %s, which must end first: end that session, or delete this subsession", ErrInvalidTransition, run, slot.Host)
}

// leftHelperSet is the helpers a recovered session starts with.
func leftHelperSet(runs []domain.RunID) map[domain.RunID]struct{} {
	if len(runs) == 0 {
		return nil
	}
	set := make(map[domain.RunID]struct{}, len(runs))
	for _, run := range runs {
		set[run] = struct{}{}
	}
	return set
}

// holdHelperPlace holds a place beside host for a launch that was decided
// to run there, while its caller still holds the lock that decision was
// made under. From here host refuses what would move or rebuild its VM,
// and the hold counts against the VM's room. False is a host that takes
// no helper now: one that a move or a mode switch has claimed, that does
// not run, or whose places are taken or held.
func (s *Scheduler) holdHelperPlace(host domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.runs[host]
	if e == nil || !e.runsHelpersLocked() || e.accountSwap != nil || e.replacing || e.finalizing || e.moving || e.switching != "" || len(e.helpers)+e.helperHolds >= s.cfg.HelperRoom {
		return false
	}
	e.helperHolds++
	return true
}

// dropHelperHoldLocked gives back a place a launch holds beside host and
// has not taken. The caller holds Scheduler.mu.
func (s *Scheduler) dropHelperHoldLocked(host domain.RunID) {
	if e := s.runs[host]; e != nil && e.helperHolds > 0 {
		e.helperHolds--
	}
}

// dropHeldPlaceLocked is dropHelperHoldLocked for the place entry's launch
// handed to it, once. The caller holds Scheduler.mu.
func (s *Scheduler) dropHeldPlaceLocked(entry *supervised) {
	if entry != nil && entry.helper != nil && entry.helper.held {
		entry.helper.held = false
		s.dropHelperHoldLocked(entry.helper.host)
	}
}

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
	// ValuesErr is why the record of the parent's VM cannot keep the
	// subsession's secret variables.
	ValuesErr error
	// AgentErr is why the agent's state does not fit a shared VM
	// (helperStateOf), nil when it does.
	AgentErr error
	// Shown is whether the agent's state names directories of the helper's
	// layer that the guest shows inside one of the helper's own.
	Shown bool
	// Guest asks the parent's guest about helpers. It is asked only for a
	// subsession nothing else keeps out of the VM.
	Guest func() (guest.Info, error)
	// Placed counts the live helpers of the parent's VM, Room how many the
	// server lets one VM hold and MaxLive the parent's live-helper limit.
	Placed  int
	Room    int
	MaxLive int
}

// otherSession returns how the subsession differs from its parent in what
// a helper shares with its session: the home, the owner, the login, the
// agent, the mode and the permission. It is asked again where the place
// is taken, of the parent as it is then.
func (p helperPlacing) otherSession() string {
	parent := p.Parent
	switch {
	case parent.Machine != "":
		return "the parent's VM is on another machine"
	case parent.HomeMember() != parent.MemberID:
		return "the parent was handed to its owner and still runs on the previous owner's home"
	case p.Owner != parent.MemberID:
		return "another owner than the parent's"
	case p.Account.Member != p.Owner || !personalAccount(parent):
		return "a subsession requires its owner's own login"
	case p.Account.Member != parent.AccountMember():
		return "another account than the parent's"
	case p.Account.Login != parent.AccountLogin:
		return "another login than the parent's"
	case p.Harness != parent.Harness:
		return "another agent than the parent's, whose VM holds the parent's agent only"
	case p.Mode != domain.LaunchACP || parent.Mode != domain.LaunchACP:
		return "only an Enhanced subsession of an Enhanced session runs beside it"
	case p.Permission != parent.Permission:
		// Whether what leaves the VM passes the host's proxy is settled by
		// the VM's network, and the VM's user and gates are the parent's.
		return "another permission than the parent's"
	}
	return ""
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
	if !p.Enabled {
		return domain.HelpersOff
	}
	if reason := p.otherSession(); reason != "" {
		return reason
	}
	switch {
	case p.Carried:
		return "the parent runs as a carried session"
	case p.ValuesErr != nil:
		return p.ValuesErr.Error()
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
	case p.Shown && !info.HelperShown:
		return "the parent's VM shows a helper no directory of its layer inside one of its own, where its agent writes its conversations"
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
