package scheduler

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acpkeeper"
	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// helperSandbox is where a run that is a helper runs: beside host's
// session, in host's VM. links, set once it has its place, names the host
// socket each vsock port of that place reaches.
type helperSandbox struct {
	host  domain.RunID
	links map[uint32]string
	ref   guest.HelperRef
	// held is set while the run's launch holds a place beside host that
	// no row records yet (holdHelperPlace).
	held bool
	// cleanAfter is when the next cleanup of the helper's tree may be
	// tried, after one that could not publish its work.
	cleanAfter time.Time
	// filesChanged says the run's session directory was written since the
	// guest last got it, filesPlaced that the helper is placed and takes
	// it again, and filesSending that sendHelperFiles runs for it.
	filesChanged, filesPlaced, filesSending bool
}

const (
	// helperPlacePorts is how many vsock ports each place of a VM has for
	// the sockets of the helper in it.
	helperPlacePorts = 16
	// helperStartLimit bounds the guest calls that start a helper.
	helperStartLimit = 2 * time.Minute
)

func helperPorts(place int) []uint32 {
	ports := make([]uint32, helperPlacePorts)
	for i := range ports {
		ports[i] = guest.HelperPortBase + uint32(place*helperPlacePorts+i)
	}
	return ports
}

// startHelper is what creating and starting a sandbox is for a run that
// runs beside its session: it takes a place in the session's VM, gives the
// helper its own sockets, session directory and tree there, and starts its
// main process with spec's command and environment. profile is the
// agent's. The ID it returns is the helper's, under which the run's
// commands start in the helper. A start that fails once the helper has its
// place returns that ID with the error, for the caller to end the helper.
func (s *Scheduler) startHelper(ctx context.Context, entry *supervised, run *domain.Run, profile harness.Profile, spec runtime.Spec) (runtime.ID, error) {
	hr := s.cfg.Helpers
	if hr == nil {
		return "", errors.New("scheduler: this server runs no subsession beside its session")
	}
	// The parent's end ends each helper under the helper's lifecycle lock,
	// so it neither misses a place this start takes nor frees one while
	// this start still makes the helper in it.
	if err := entry.lockLifecycle(ctx); err != nil {
		return "", err
	}
	defer entry.lifecycleMu.Unlock()
	s.mu.Lock()
	sb := entry.helper
	host, coordDir := s.runs[sb.host], entry.coordDir
	up := host != nil && host.workspaceID == run.WorkspaceID && host.runsHelpersLocked()
	var home string
	if up {
		home = host.home
		// The launch's hold becomes the run's own, which the end of the
		// helper, or this start where it takes no place, gives back.
		host.holdHelperLocked(run.ID)
	}
	s.dropHeldPlaceLocked(entry)
	s.mu.Unlock()
	if !up {
		return "", fmt.Errorf("session %s, which this subsession runs beside, is not running", sb.host)
	}
	placed := false
	defer func() {
		if !placed {
			s.mu.Lock()
			delete(host.helpers, run.ID)
			s.mu.Unlock()
		}
	}()
	state, err := helperStateOf(profile, home)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, helperStartLimit)
	defer cancel()
	g, err := hr.HelperGuest(ctx, sb.host)
	if err != nil {
		return "", err
	}
	// Only a guest that reports helper-keepers reads RootPrivate, which
	// gives the helper the directory of its own agent's keeper.
	info, err := g.Ping(ctx)
	if err != nil {
		return "", fmt.Errorf("ask the guest of session %s what a helper gets: %w", sb.host, err)
	}
	if !info.HelperKeepers {
		return "", fmt.Errorf("the guest of session %s gives a helper no directory of root's", sb.host)
	}
	// A guest that does not report helper-shown starts the helper without
	// them, and what its agent writes there reaches no copy.
	if len(state.Shown) > 0 && !info.HelperShown {
		return "", fmt.Errorf("the guest of session %s shows a helper no directory of its layer inside one of its own", sb.host)
	}
	git, err := hr.HelperGit(ctx, sb.host)
	if err != nil {
		return "", err
	}
	uid, gid, err := hr.HelperUser(ctx, sb.host)
	if err != nil {
		return "", err
	}
	// A write from here on is not in what the start reads, and is sent
	// once the helper is placed.
	s.mu.Lock()
	sb.filesChanged = false
	s.mu.Unlock()
	files, err := helperFiles(coordDir)
	if err != nil {
		return "", err
	}
	// The launch chose this VM before it held a place in it, and the
	// session may have changed login or mode in between.
	parent, err := s.cfg.Store.GetRun(ctx, sb.host)
	if err != nil {
		return "", fmt.Errorf("read session %s, which this subsession runs beside: %w", sb.host, err)
	}
	if reason := (helperPlacing{Parent: parent, Owner: run.MemberID, Account: run.Account(), Harness: run.Harness, Mode: run.Mode, Permission: run.Permission}).otherSession(); reason != "" {
		return "", fmt.Errorf("session %s no longer takes this subsession beside it: %s", sb.host, reason)
	}
	ref := guest.HelperRef{Run: string(run.ID), Incarnation: strings.ToLower(rand.Text())}
	slot, err := s.cfg.HelperSlots.PlaceHelper(ctx, run.ID, sb.host, ref.Generation, ref.Incarnation, s.cfg.HelperRoom, time.Now().UTC())
	if err != nil {
		return "", fmt.Errorf("take a place in the VM of session %s: %w", sb.host, err)
	}
	placed = true
	id := hr.HelperID(sb.host, ref)
	s.mu.Lock()
	sb.ref = ref
	ending := host.endingLocked()
	s.mu.Unlock()
	fail := func(step string, cause error) (runtime.ID, error) {
		return id, fmt.Errorf("%s: %w", step, cause)
	}
	if ending {
		return fail("take a place in the VM", fmt.Errorf("session %s is ending", sb.host))
	}
	sockets, links, err := hr.HelperSockets(spec.Mounts, helperPorts(slot.Place))
	if err != nil {
		return fail("list the helper's sockets", err)
	}
	s.mu.Lock()
	sb.links = links
	s.mu.Unlock()
	if err = hr.LinkHelperSockets(sb.host, links); err != nil {
		return fail("link the helper's sockets", err)
	}
	address, err := hr.HelperAddress(ctx, sb.host, run.ID)
	if err != nil {
		return fail("give the helper an address", err)
	}
	tree := string(run.ID)
	err = g.StartHelper(ctx, guest.HelperSpec{
		Address: address,
		Ref:     ref,
		Trees:   []guest.HelperTree{{Key: tree, ParentKey: string(sb.host), Commit: run.BaseCommit, Branch: run.Branch}},
		Sockets: sockets, Files: files,
		// The keeper of the helper's agent listens here, out of reach of
		// the agent's user.
		RootPrivate: []string{acpkeeper.SocketRoot},
		Private:     state.Private, Overlay: state.Overlay, Seed: state.Seed, Loopbacks: state.Loopbacks,
		Through: state.Through, Conversations: state.Conversations, Shown: state.Shown,
		UID: uid, GID: gid,
	})
	if err != nil {
		return fail("start the helper", err)
	}
	if err = git.Cut(ctx, ref, tree); err != nil {
		return fail("cut the helper's tree", err)
	}
	env := sessionEnv(spec.Env)
	pairs := make([]string, 0, len(env))
	for _, name := range slices.Sorted(maps.Keys(env)) {
		pairs = append(pairs, name+"="+env[name])
	}
	if err = hr.StartHelperMain(ctx, id, runtime.ExecSpec{Argv: spec.Command, Env: pairs, WorkingDir: spec.WorkingDir, Cols: 80, Rows: 24}, spec.SecretEnv); err != nil {
		return fail("start the helper's main process", err)
	}
	if err = s.cfg.HelperSlots.MoveHelperSlot(ctx, run.ID, ref.Incarnation, store.HelperPlaced, time.Now().UTC(), store.HelperStarting); err != nil {
		return fail("record the helper as placed", err)
	}
	s.mu.Lock()
	sb.filesPlaced = true
	s.sendHelperFilesLocked(entry)
	s.mu.Unlock()
	slog.Info("scheduler: subsession runs beside its session", "run", run.ID, "session", sb.host, "place", slot.Place)
	return id, nil
}

// helperFiles reads the files of a run's session directory, which a helper
// gets a copy of, at its start and after each write: the guest gives a helper no
// directory of the host. The temporary file of a write is no file of the
// directory. A file that went between the listing and its read was removed,
// and that removal has the directory read again.
func helperFiles(dir string) ([]guest.HelperFile, error) {
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("scheduler: read the helper's session directory: %w", err)
	}
	var files []guest.HelperFile
	for _, entry := range entries {
		if entry.Type()&fs.ModeType != 0 || coord.TempFile(entry.Name()) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("scheduler: read the helper's session directory: %w", err)
		}
		files = append(files, guest.HelperFile{Path: path.Join(coordtransport.MountDir, entry.Name()), Data: data})
	}
	return files, nil
}

// helperCommitScript commits everything in the tree it runs in, as its
// first argument, when anything changed: the guest parks a tree's commits
// and refuses one with uncommitted files.
const helperCommitScript = `git add -A && { git diff --cached --quiet || git commit -q --no-verify -m "$1"; }`

// endHelper ends run's helper without saving anything of it: what the
// session's checkout cannot take is left behind.
func (s *Scheduler) endHelper(ctx context.Context, run domain.RunID) error {
	_, _, err := s.endHelperWhere(ctx, run, "", false, false, false, nil)
	return err
}

// endHelperWhere ends run's helper in the guest's order and frees its
// place. It returns nothing for a run that has no place, or no longer has
// one. With a commit message it first commits what the helper left in its
// tree, and keeps work the session's checkout cannot take; without one it
// leaves that work behind. up is false for a helper whose session's VM is
// gone, which went with it. With lost it frees the place of a helper whose
// session's VM stands but will not run again, as it does for one whose VM
// is gone. An end that saves leaves nothing behind: a commit
// that fails, or a tree the guest refuses to park as it is, ends the call
// with errUnsaved for the caller to try again. spent says the caller's
// tries have run out, and only then is what cannot be saved left behind.
// With first the parked commit is published before anything of the helper
// is removed, and a publish that fails ends the call.
func (s *Scheduler) endHelperWhere(ctx context.Context, run domain.RunID, commit string, lost, spent, first bool, keep func(context.Context, HelperGuest, guest.HelperRef)) (ended helperEnded, up bool, err error) {
	slots := s.cfg.HelperSlots
	slot, err := slots.GetHelperSlot(ctx, run)
	if errors.Is(err, store.ErrNotFound) || err == nil && slot.State == store.HelperRemoved {
		return helperEnded{}, true, nil
	}
	if err != nil {
		return helperEnded{}, false, err
	}
	hr := s.cfg.Helpers
	if hr == nil {
		// This server runs no session in a VM, so the VM the place is in
		// is not there for it to ask.
		if err = slots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperRemoved, time.Now().UTC(), store.HelperStarting, store.HelperPlaced, store.HelperEnding); err != nil {
			return helperEnded{}, false, err
		}
		s.mu.Lock()
		s.forgetHelperLocked(slot.Host, slot.Run)
		s.mu.Unlock()
		return helperEnded{NoVM: true}, true, nil
	}
	ref := guest.HelperRef{Run: string(slot.Run), Generation: slot.Generation, Incarnation: slot.Incarnation}
	ports := helperPorts(slot.Place)
	// What the host keeps of the helper goes before its slot is closed, so
	// an end that stops at that write, and is made again, leaves none of it.
	// While the runtime still keeps some of it the slot stays open.
	removed := func(ports []uint32) error {
		hr.UnlinkHelperSockets(slot.Host, ports)
		if forgetErr := hr.ForgetHelper(hr.HelperID(slot.Host, ref)); forgetErr != nil {
			return fmt.Errorf("forget the helper: %w", forgetErr)
		}
		return nil
	}
	s.mu.Lock()
	host := s.runs[slot.Host]
	up = !lost && host != nil && !host.gone && host.containerID != "" && !host.status.Terminal()
	// While recovery installs the sessions, one that is not there yet is
	// not one whose VM runs no more.
	installing := host == nil && s.leftHelpers != nil
	s.mu.Unlock()
	if installing {
		return helperEnded{}, false, fmt.Errorf("scheduler: session %s, which subsession %s runs beside, is not taken up yet", slot.Host, slot.Run)
	}
	if !up {
		if err = removed(ports); err == nil {
			err = slots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperRemoved, time.Now().UTC(), store.HelperStarting, store.HelperPlaced, store.HelperEnding)
		}
	} else {
		if slot.State == store.HelperStarting {
			// Recorded before the guest is asked, so that a start that
			// failed is known as one when the guest does not answer.
			if err = slots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperEnding, time.Now().UTC(), store.HelperStarting); err != nil {
				return helperEnded{}, up, err
			}
		}
		var g HelperGuest
		var git HelperGit
		reach, cancel := context.WithTimeout(ctx, defaultHelperLimits.Reach)
		if g, err = hr.HelperGuest(reach, slot.Host); err == nil {
			git, err = hr.HelperGit(reach, slot.Host)
		}
		cancel()
		if err != nil {
			return helperEnded{}, up, err
		}
		ender := helperEnder{
			guest: g, git: git, slots: slots, limits: defaultHelperLimits, now: func() time.Time { return time.Now().UTC() },
			removed: removed,
			keep:    keep,
		}
		if first {
			ender.parked = func(ctx context.Context, head string) error {
				if _, pubErr := s.cfg.Git.PublishHelperBranch(ctx, slot.Run, slot.Host, head); pubErr != nil {
					return fmt.Errorf("publish commit %s before the tree is removed: %w", head, pubErr)
				}
				return nil
			}
		}
		// A start that did not finish has no work to save.
		save := commit != "" && slot.State != store.HelperStarting
		// Nothing is started in a helper whose environment the VM's record
		// does not hold: its work is parked as it was committed.
		var kept bool
		if kept, err = hr.HelperEnvKept(hr.HelperID(slot.Host, ref)); err != nil {
			return helperEnded{}, up, err
		}
		commits := save && kept
		if commits && (slot.State == store.HelperEnding || slot.LeftBehind) {
			// An earlier end, or a publish whose thaw failed, held the
			// helper still: what its tree holds since is committed in it,
			// thawed, as in one that runs.
			// The row still says what the park left behind, so the next
			// try thaws and clears again.
			thawErr, rowErr := ender.thaw(ctx, slot, ref)
			if rowErr != nil {
				return helperEnded{}, up, rowErr
			}
			if commits = thawErr == nil; commits && slot.State == store.HelperEnding {
				if err = slots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperPlaced, ender.now(), store.HelperEnding); err != nil {
					return helperEnded{}, up, err
				}
				slot.State = store.HelperPlaced
			}
		}
		if commits {
			commitIn := func() error { return s.commitInHelper(ctx, hr.HelperID(slot.Host, ref), commit) }
			err = commitIn()
			// FAILED_PRECONDITION is the guest's answer for a helper that
			// takes no process: one frozen, as under a pause, which a thaw
			// ends, or one whose tree was never cut.
			if status.Code(err) == codes.FailedPrecondition {
				// A row that says what a park left behind was thawed above.
				if thawErr, _ := ender.thaw(ctx, slot, ref); thawErr == nil {
					err = commitIn()
				}
			}
			switch status.Code(err) {
			case codes.OK:
			case codes.NotFound:
				// The guest holds no such helper: the quiesce below says so
				// too, and closes the row.
			case codes.FailedPrecondition:
				// The helper takes no process. The park decides: the guest
				// parks a tree that was never cut as empty, and refuses
				// one that holds uncommitted files.
			default:
				// Only git's own refusal spends a try and, with the tries
				// spent, goes on to the park that leaves files behind.
				if !errors.Is(err, errUnsaved) || !spent {
					return helperEnded{}, up, fmt.Errorf("commit it in its tree: %w", err)
				}
			}
		}
		// No commit can be started in a helper whose environment was not
		// kept, so no later try saves what its tree holds uncommitted.
		ended, err = ender.end(ctx, slot, []string{string(slot.Run)}, ports, !save || !kept || spent)
		if errors.Is(err, errQuiesce) && status.Code(err) == codes.NotFound {
			// NOT_FOUND is the guest's answer for a helper it holds no
			// record of, as when its start wrote none or its removal ended
			// before the row moved: nothing of it is left to park or remove.
			if err = removed(ports); err == nil {
				// A removal ended only after a park, which the row holds.
				ended.Head, ended.KeptRef, ended.Discarded = slot.Head, slot.KeptRef, slot.LeftBehind
				ended.NoRecord = slot.Head == ""
				err = slots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperRemoved, ender.now(), store.HelperEnding)
			}
		}
		if errors.Is(err, errQuiesce) && status.Code(err) == codes.FailedPrecondition {
			// FAILED_PRECONDITION at the quiesce is a helper the guest is
			// removing: a RemoveHelper did not finish, and the guest began
			// it only with every tree parked and the conversations copied.
			// The removal is made again. The guest refuses it for any
			// other helper it gives this code for, and the end waits.
			if ender.call(ctx, ender.limits.Remove, func(ctx context.Context) error { return g.RemoveHelper(ctx, ref) }) == nil {
				if err = removed(ports); err == nil {
					ended.Head, ended.KeptRef, ended.Discarded = slot.Head, slot.KeptRef, slot.LeftBehind
					err = slots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperRemoved, ender.now(), store.HelperEnding)
				}
			}
		}
		ended.Uncommitted = save && ended.Discarded
	}
	if err != nil {
		return ended, up, err
	}
	if up && ended.Head != "" && !first {
		// The session's checkout holds the commit either way, and the note
		// on the subsession says where: a publish that fails holds no end.
		_, ended.Unpublished = s.cfg.Git.PublishHelperBranch(ctx, slot.Run, slot.Host, ended.Head)
	}
	s.mu.Lock()
	s.forgetHelperLocked(slot.Host, slot.Run)
	s.mu.Unlock()
	return ended, up, nil
}

// endHelpersOf ends every helper in entry's VM before entry's own end
// stops that VM: a helper's work is parked while the guest still answers.
// An end that saves keeps each helper's work, and any other leaves behind
// what the checkout cannot take. False means entry's end waits for its
// next try. With lost, entry's VM will not run again, and each helper's
// place is freed without its guest.
func (s *Scheduler) endHelpersOf(ctx context.Context, entry *supervised, intent *endIntent, lost bool) bool {
	slots, err := s.helpersOf(ctx, entry.runID)
	if err != nil {
		s.retryEnd(entry, err)
		return false
	}
	// A helper's commit goes to a checkout disk the session's limit holds.
	lift := sync.OnceFunc(func() {
		s.mu.Lock()
		cid := entry.containerID
		s.mu.Unlock()
		s.liftDiskBudget(ctx, entry, cid)
	})
	for _, slot := range slots {
		s.mu.Lock()
		helper := s.helperOfLocked(slot)
		s.mu.Unlock()
		var commit string
		if intent.Step == protocol.SandboxStepSave {
			commit = intent.Prefix + "subsession " + string(slot.Run)
		}
		if helper != nil {
			// The helper's own end does not run beside this one.
			if err = helper.lockLifecycle(ctx); err != nil {
				s.retryEnd(entry, err)
				return false
			}
			if commit != "" {
				commit = intent.Prefix + taskLine(helper.task)
			}
			// Stopped while the helper is there to ask: its own end, which
			// follows, finds its agent stopped and the helper gone.
			stopCtx, cancel := context.WithTimeout(ctx, recoveryStepTimeout)
			stopErr := s.entryDriver(helper).Stop(stopCtx, slot.Run)
			cancel()
			if stopErr != nil {
				slog.Warn("scheduler: stop the agent of a subsession whose session ends", "run", slot.Run, "error", stopErr)
			}
		}
		// Read under the helper's lock, which the helper's own end holds
		// for its whole length: one that kept the place has dropped the
		// run by now, or runs after this and finds the place closed.
		s.mu.Lock()
		known := s.runs[slot.Run] != nil
		s.mu.Unlock()
		// A subsession that ended and left its place is not opened again
		// from when its place goes until the record this end publishes its
		// branch by is discarded: a checkout built meanwhile would go with
		// that record.
		reserved := func() {}
		if !known {
			_, release, holdErr := s.holdKept(ctx, slot.Run)
			switch {
			case holdErr == nil:
				reserved = release
			case errors.Is(holdErr, errKeptBusy):
				// The run is another's by now, and so is its record.
				known = true
			default:
				if helper != nil {
					helper.lifecycleMu.Unlock()
				}
				s.retryEnd(entry, fmt.Errorf("hold subsession %s, which ran beside the session: %w", slot.Run, holdErr))
				return false
			}
		}
		if commit != "" && !lost {
			lift()
		}
		ended, up, err := s.endHelperWhere(ctx, slot.Run, commit, lost, intent.unsavedSpent(slot.Run), false, nil)
		if helper != nil {
			helper.lifecycleMu.Unlock()
		}
		if err != nil {
			reserved()
			s.countUnsaved(entry, slot.Run, err)
			s.retryEnd(entry, fmt.Errorf("end subsession %s, which runs beside the session: %w", slot.Run, err))
			return false
		}
		if helper != nil {
			// An end of the helper's own that waits to try again is due now.
			s.updateEnd(helper, func(i *endIntent) { i.RetryAt = time.Time{} })
		}
		if !known {
			// The subsession ended and left its place, with the record this
			// end published its branch by.
			s.discardHelperCheckout(ctx, slot.Run)
		}
		reserved()
		note := helperEndNote(slot.Host, ended, up)
		if lost {
			note = fmt.Sprintf(helperKeptNote, slot.Host)
		}
		if note != "" {
			// A helper is in its session's workspace, and the server may
			// hold nothing for a helper an earlier server left.
			s.publishAgentNote(ctx, entry.workspaceID, slot.Run, "", note)
		}
	}
	return true
}

// helperOfLocked returns the run that slot is the place of, where the
// server holds it. A run opened again in a sandbox of its own since is not
// the helper the place is for. An end taken over from an earlier server
// has no ref yet and is known by its sandbox. The caller holds s.mu.
func (s *Scheduler) helperOfLocked(slot *store.HelperSlot) *supervised {
	entry := s.runs[slot.Run]
	if entry == nil || entry.helper == nil {
		return nil
	}
	ref := guest.HelperRef{Run: string(slot.Run), Generation: slot.Generation, Incarnation: slot.Incarnation}
	if hr := s.cfg.Helpers; entry.helper.ref == (guest.HelperRef{}) && hr != nil && entry.containerID == hr.HelperID(slot.Host, ref) {
		entry.helper.ref = ref
	}
	if entry.helper.ref.Incarnation != slot.Incarnation {
		return nil
	}
	return entry
}

// helpersOf lists the places taken in host's VM.
func (s *Scheduler) helpersOf(ctx context.Context, host domain.RunID) ([]*store.HelperSlot, error) {
	if s.cfg.HelperSlots == nil {
		return nil, nil
	}
	slots, err := s.cfg.HelperSlots.LiveHelperSlots(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slots, func(slot *store.HelperSlot) bool { return slot.Host != host }), nil
}

// sharedVMRefusalLocked refuses a change that would move or rebuild a VM
// two sessions run in. The caller holds Scheduler.mu.
func (e *supervised) sharedVMRefusalLocked(change string) string {
	switch {
	case e.sharesVMLocked():
		return "the session shares its VM with a subsession, so it cannot " + change + "; try again after the subsession has ended, or cancel the subsession first"
	case e.helper != nil:
		return "the subsession runs in its parent session's VM, so it cannot " + change
	}
	return ""
}

// endLeftStart ends the place of run, whose start an earlier server did
// not finish, beside a session recovery has installed if it runs. No
// subsession worked in its tree. A place it cannot end stays until its
// session ends.
//
// A place whose start finished is not ended here: the subsession may have
// worked in its tree, which its session's end commits and parks. Its
// helper is held still until then, where its guest answers.
func (s *Scheduler) endLeftStart(ctx context.Context, run domain.RunID) {
	hr, slots := s.cfg.Helpers, s.cfg.HelperSlots
	if slots == nil {
		return
	}
	slot, err := slots.GetHelperSlot(ctx, run)
	if errors.Is(err, store.ErrNotFound) || err == nil && slot.State == store.HelperRemoved {
		return
	}
	if err == nil && slot.State == store.HelperStarting {
		err = s.endHelperOfEnded(ctx, run)
	} else if err == nil && hr != nil {
		reach, cancel := context.WithTimeout(ctx, defaultHelperLimits.Reach)
		defer cancel()
		var g HelperGuest
		if g, err = hr.HelperGuest(reach, slot.Host); err == nil {
			err = g.QuiesceHelper(reach, guest.HelperRef{Run: string(slot.Run), Generation: slot.Generation, Incarnation: slot.Incarnation})
		}
	}
	if err != nil {
		slog.Warn("scheduler: end or hold still a subsession's place whose record cannot be read", "run", run, "error", err)
	}
}

// forgetHelperLocked takes run, whose place is closed, out of what host
// holds. Run's last use of the VM becomes host's, whose release clock would
// otherwise start from before run worked there. The caller holds
// Scheduler.mu.
func (s *Scheduler) forgetHelperLocked(host, run domain.RunID) {
	if entry := s.runs[host]; entry != nil {
		if left := s.runs[run]; left != nil {
			noteUseLocked(entry, left.lastUsed)
			s.keepTimedLocked(entry)
		}
		delete(entry.helpers, run)
	}
	if s.leftHelpers != nil {
		s.leftHelpers[host] = slices.DeleteFunc(s.leftHelpers[host], func(left domain.RunID) bool { return left == run })
	}
}
