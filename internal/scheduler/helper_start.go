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
	"time"

	"github.com/3xDevOps/cloudfield/internal/acpkeeper"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// helperSandbox is where a run that is a helper runs: beside host's
// session, in host's VM. ref and ports are set once it has its slot.
type helperSandbox struct {
	host  domain.RunID
	ref   guest.HelperRef
	ports []uint32
	// held is set while the run's launch holds a place beside host that
	// no row records yet (holdHelperPlace).
	held bool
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
// place ends the helper in the guest's order and leaves the place free.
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
	git, err := hr.HelperGit(ctx, sb.host)
	if err != nil {
		return "", err
	}
	uid, gid, err := hr.HelperUser(ctx, sb.host)
	if err != nil {
		return "", err
	}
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
	sb.ref, sb.ports = ref, helperPorts(slot.Place)
	ending := host.endingLocked()
	s.mu.Unlock()
	fail := func(step string, cause error) (runtime.ID, error) {
		if endErr := s.endHelper(context.WithoutCancel(ctx), run.ID); endErr != nil {
			cause = errors.Join(cause, fmt.Errorf("scheduler: end the helper that did not start: %w", endErr))
			// The run stays supervised, as one whose sandbox could not be
			// removed, for its place to be ended on a later try.
			s.mu.Lock()
			entry.destroyPending, entry.cleanupError = true, cleanupRuntimeError
			_ = s.writeSidecar(entry.sidecar())
			s.mu.Unlock()
		}
		return "", fmt.Errorf("%s: %w", step, cause)
	}
	if ending {
		return fail("take a place in the VM", fmt.Errorf("session %s is ending", sb.host))
	}
	sockets, links, err := hr.HelperSockets(spec.Mounts, sb.ports)
	if err != nil {
		return fail("list the helper's sockets", err)
	}
	if err = hr.LinkHelperSockets(sb.host, links); err != nil {
		return fail("link the helper's sockets", err)
	}
	tree := string(run.ID)
	err = g.StartHelper(ctx, guest.HelperSpec{
		Ref:     ref,
		Trees:   []guest.HelperTree{{Key: tree, ParentKey: string(sb.host), Commit: run.BaseCommit, Branch: run.Branch}},
		Sockets: sockets, Files: files,
		// The keeper of the helper's agent listens here, out of reach of
		// the agent's user.
		RootPrivate: []string{acpkeeper.SocketRoot},
		Private:     state.Private, Overlay: state.Overlay, Seed: state.Seed, Loopbacks: state.Loopbacks,
		Through: state.Through, Conversations: state.Conversations,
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
	if err = hr.StartHelperMain(ctx, id, runtime.ExecSpec{Argv: spec.Command, Env: pairs, WorkingDir: spec.WorkingDir, Cols: 80, Rows: 24}); err != nil {
		return fail("start the helper's main process", err)
	}
	if err = s.cfg.HelperSlots.MoveHelperSlot(ctx, run.ID, ref.Incarnation, store.HelperPlaced, time.Now().UTC(), store.HelperStarting); err != nil {
		return fail("record the helper as placed", err)
	}
	slog.Info("scheduler: subsession runs beside its session", "run", run.ID, "session", sb.host, "place", slot.Place)
	return id, nil
}

// helperFiles reads the files of a run's session directory, which a helper
// gets a copy of as they are at its start: the guest gives a helper no
// directory of the host.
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
		if entry.Type()&fs.ModeType != 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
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
	_, _, err := s.endHelperWhere(ctx, run, "", false, false)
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
func (s *Scheduler) endHelperWhere(ctx context.Context, run domain.RunID, commit string, lost, spent bool) (ended helperEnded, up bool, err error) {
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
	s.mu.Lock()
	host := s.runs[slot.Host]
	up = !lost && host != nil && !host.gone && host.containerID != "" && !host.status.Terminal()
	// A process started in a helper gets the environment the server that
	// started the helper holds for it.
	own := s.runs[slot.Run]
	ours := own != nil && own.helper != nil
	// While recovery installs the sessions, one that is not there yet is
	// not one whose VM runs no more.
	installing := host == nil && s.leftHelpers != nil
	s.mu.Unlock()
	if installing {
		return helperEnded{}, false, fmt.Errorf("scheduler: session %s, which subsession %s runs beside, is not taken up yet", slot.Host, slot.Run)
	}
	if !up {
		hr.UnlinkHelperSockets(slot.Host, ports)
		err = slots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperRemoved, time.Now().UTC(), store.HelperStarting, store.HelperPlaced, store.HelperEnding)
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
			unlink: func(ports []uint32) { hr.UnlinkHelperSockets(slot.Host, ports) },
		}
		// A thawed helper's tree still holds what a park left behind, and
		// the guest answers the next park anew: the row stops saying so,
		// also for a later try.
		thaw := func() error {
			thawErr := ender.call(ctx, ender.limits.Thaw, func(ctx context.Context) error { return g.FreezeHelper(ctx, ref, false) })
			if thawErr != nil || !slot.LeftBehind {
				return thawErr
			}
			slot.LeftBehind = false
			return slots.SetHelperSlotParked(ctx, slot.Run, slot.Incarnation, slot.Head, slot.KeptRef, false, ender.now())
		}
		// A start that did not finish has no work to save.
		save := commit != "" && slot.State != store.HelperStarting
		// Nothing is started in a helper an earlier server left: its work
		// is parked as it was committed.
		commits := save && ours
		if commits && slot.State == store.HelperEnding {
			// An earlier end held the helper still and did not finish: what
			// its tree holds since is committed in it, thawed, as in one
			// that runs.
			if commits = thaw() == nil; commits {
				if err = slots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperPlaced, ender.now(), store.HelperEnding); err != nil {
					return helperEnded{}, up, err
				}
				slot.State = store.HelperPlaced
			}
		}
		if commits {
			commitIn := func() error {
				// The runtime sends a kill to a commit this limit cuts
				// short. A git of it that still runs holds the index's
				// lock, on which the next try's commit fails and repeats.
				bounded, cancel := context.WithTimeout(ctx, ender.limits.Commit)
				defer cancel()
				code, _, errOut, execErr := s.cfg.Runtime.Exec(bounded, hr.HelperID(slot.Host, ref), []string{"/bin/sh", "-c", helperCommitScript, "commit", commit}, s.cfg.WorktreeMount)
				if execErr == nil && code != 0 {
					execErr = fmt.Errorf("%w: git exited %d: %s", errUnsaved, code, strings.TrimSpace(errOut))
				}
				return execErr
			}
			err = commitIn()
			// FAILED_PRECONDITION is the guest's answer for a helper that
			// takes no process: one frozen, as under a pause, which a thaw
			// ends, or one whose tree was never cut.
			if status.Code(err) == codes.FailedPrecondition && thaw() == nil {
				err = commitIn()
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
		// No commit can be started in a helper an earlier server left, so
		// no later try saves what its tree holds uncommitted.
		ended, err = ender.end(ctx, slot, []string{string(slot.Run)}, ports, !save || !ours || spent)
		if errors.Is(err, errQuiesce) && status.Code(err) == codes.NotFound {
			// NOT_FOUND is the guest's answer for a helper it holds no
			// record of, as when its start wrote none or its removal ended
			// before the row moved: nothing of it is left to park or remove.
			hr.UnlinkHelperSockets(slot.Host, ports)
			// A removal ended only after a park, which the row holds.
			ended.Head, ended.KeptRef, ended.Discarded = slot.Head, slot.KeptRef, slot.LeftBehind
			ended.NoRecord = slot.Head == ""
			err = slots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperRemoved, ender.now(), store.HelperEnding)
		}
		if errors.Is(err, errQuiesce) && status.Code(err) == codes.FailedPrecondition {
			// FAILED_PRECONDITION at the quiesce is a helper the guest is
			// removing: a RemoveHelper did not finish, and the guest began
			// it only with every tree parked and the conversations copied.
			// The removal is made again. The guest refuses it for any
			// other helper it gives this code for, and the end waits.
			if ender.call(ctx, ender.limits.Remove, func(ctx context.Context) error { return g.RemoveHelper(ctx, ref) }) == nil {
				hr.UnlinkHelperSockets(slot.Host, ports)
				ended.Head, ended.KeptRef, ended.Discarded = slot.Head, slot.KeptRef, slot.LeftBehind
				err = slots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperRemoved, ender.now(), store.HelperEnding)
			}
		}
		ended.Uncommitted = save && ended.Discarded
	}
	if err != nil {
		return ended, up, err
	}
	hr.ForgetHelper(hr.HelperID(slot.Host, ref))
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
	for _, slot := range slots {
		s.mu.Lock()
		helper := s.runs[slot.Run]
		// A run opened again in a sandbox of its own since is not the
		// helper this place is for.
		if helper != nil && (helper.helper == nil || helper.helper.ref.Incarnation != slot.Incarnation) {
			helper = nil
		}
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
		ended, up, err := s.endHelperWhere(ctx, slot.Run, commit, lost, intent.unsavedSpent(slot.Run))
		if helper != nil {
			helper.lifecycleMu.Unlock()
		}
		if err != nil {
			s.countUnsaved(entry, slot.Run, err)
			s.retryEnd(entry, fmt.Errorf("end subsession %s, which runs beside the session: %w", slot.Run, err))
			return false
		}
		if helper != nil {
			// An end of the helper's own that waits to try again is due now.
			s.updateEnd(helper, func(i *endIntent) { i.RetryAt = time.Time{} })
		}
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

// leaveHelper reports whether r has a place beside a session, in that
// session's VM. A server that starts takes up no such run again: it holds
// the helper still where its guest answers, so that no process of it runs
// on with nothing watching, leaves its tree and its place for the end its
// session gives it, and ends the run as interrupted. installed is false
// while recovery installs the sessions: whether r's session is there is
// not known yet, so the place of a start that did not finish is ended
// once every session is, from its row (endLeftStarts).
func (s *Scheduler) leaveHelper(ctx context.Context, r *domain.Run, installed bool) bool {
	if s.cfg.HelperSlots == nil {
		return false
	}
	slot, err := s.cfg.HelperSlots.GetHelperSlot(ctx, r.ID)
	if errors.Is(err, store.ErrNotFound) || err == nil && slot.State == store.HelperRemoved {
		return false
	}
	if err != nil {
		slog.Warn("scheduler: read whether a session runs beside another", "run", r.ID, "error", err)
		return false
	}
	// A start that did not finish left no work: its place is ended when
	// the guest answers, and by its session's end when not.
	sc, scErr := s.readSidecar(r.ID)
	failed := scErr == nil && sc.DestroyPending
	hr := s.cfg.Helpers
	switch {
	case failed && installed:
		if endErr := s.endHelperOfEnded(ctx, r.ID); endErr != nil {
			slog.Warn("scheduler: end a subsession's place whose start did not finish", "run", r.ID, "error", endErr)
		}
	case failed && slot.State != store.HelperStarting:
		// The failed start moved its row on, and the record that says it
		// failed goes with the run's end here. The row says it again.
		if moveErr := s.cfg.HelperSlots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperStarting, time.Now().UTC(), store.HelperPlaced, store.HelperEnding); moveErr != nil {
			slog.Warn("scheduler: record that a subsession's start did not finish", "run", r.ID, "session", slot.Host, "error", moveErr)
		}
	case slot.State == store.HelperStarting:
		// Ended from its row once every session is installed.
	case hr != nil:
		bounded, cancel := context.WithTimeout(ctx, defaultHelperLimits.Quiesce)
		g, guestErr := hr.HelperGuest(bounded, slot.Host)
		if guestErr == nil {
			guestErr = g.QuiesceHelper(bounded, guest.HelperRef{Run: string(slot.Run), Generation: slot.Generation, Incarnation: slot.Incarnation})
		}
		cancel()
		if guestErr == nil {
			// Nothing starts in a helper held still: the end its session
			// gives it later parks what it committed and runs no commit.
			guestErr = s.cfg.HelperSlots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperEnding, time.Now().UTC(), store.HelperStarting, store.HelperPlaced)
		}
		if guestErr != nil {
			slog.Warn("scheduler: hold still a subsession left beside its session", "run", r.ID, "session", slot.Host, "error", guestErr)
		}
	}
	if !r.Status.Terminal() {
		s.interrupt(ctx, r)
	}
	s.removeSidecar(r.ID)
	return true
}

// forgetHelperLocked takes run, whose place is closed, out of what host
// holds. The caller holds Scheduler.mu.
func (s *Scheduler) forgetHelperLocked(host, run domain.RunID) {
	if entry := s.runs[host]; entry != nil {
		delete(entry.helpers, run)
	}
	if s.leftHelpers != nil {
		s.leftHelpers[host] = slices.DeleteFunc(s.leftHelpers[host], func(left domain.RunID) bool { return left == run })
	}
}
