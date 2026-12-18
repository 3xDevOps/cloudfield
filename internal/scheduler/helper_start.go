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
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// helperSandbox is where a run that is a helper runs: beside host's
// session, in host's VM. ref and ports are set once it has its slot.
type helperSandbox struct {
	host  domain.RunID
	ref   guest.HelperRef
	ports []uint32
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
	s.mu.Lock()
	sb := entry.helper
	host, coordDir := s.runs[sb.host], entry.coordDir
	up := host != nil && host.containerID != "" && host.workspaceID == run.WorkspaceID && !host.gone && !host.paused && !host.asleep() && !host.endingLocked() &&
		(host.status == domain.RunRunning || host.status == domain.RunNeedsAttention)
	var home string
	if up {
		home = host.home
	}
	s.mu.Unlock()
	if !up {
		return "", fmt.Errorf("session %s, which this subsession runs beside, is not running", sb.host)
	}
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
	ref := guest.HelperRef{Run: string(run.ID), Incarnation: strings.ToLower(rand.Text())}
	slot, err := s.cfg.HelperSlots.PlaceHelper(ctx, run.ID, sb.host, ref.Generation, ref.Incarnation, s.cfg.HelperRoom, time.Now().UTC())
	if err != nil {
		return "", fmt.Errorf("take a place in the VM of session %s: %w", sb.host, err)
	}
	id := hr.HelperID(sb.host, ref)
	s.mu.Lock()
	sb.ref, sb.ports = ref, helperPorts(slot.Place)
	host.helpers++
	s.mu.Unlock()
	fail := func(step string, cause error) (runtime.ID, error) {
		if _, endErr := s.endHelper(context.WithoutCancel(ctx), entry, true); endErr != nil {
			cause = errors.Join(cause, fmt.Errorf("scheduler: end the helper that did not start: %w", endErr))
		}
		return "", fmt.Errorf("%s: %w", step, cause)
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

// endHelper ends entry's helper in the guest's order and frees its place.
// It returns nothing for a run that has no place, or no longer has one.
// discard leaves behind work of the tree the session's checkout cannot
// take. A helper whose session's VM is gone went with it.
func (s *Scheduler) endHelper(ctx context.Context, entry *supervised, discard bool) (helperEnded, error) {
	slots := s.cfg.HelperSlots
	slot, err := slots.GetHelperSlot(ctx, entry.runID)
	if errors.Is(err, store.ErrNotFound) || err == nil && slot.State == store.HelperRemoved {
		return helperEnded{}, nil
	}
	if err != nil {
		return helperEnded{}, err
	}
	hr := s.cfg.Helpers
	if hr == nil {
		return helperEnded{}, errors.New("scheduler: this server runs no subsession beside its session, and one has a place in a VM")
	}
	ref := guest.HelperRef{Run: string(slot.Run), Generation: slot.Generation, Incarnation: slot.Incarnation}
	ports := helperPorts(slot.Place)
	s.mu.Lock()
	host := s.runs[slot.Host]
	gone := host == nil || host.gone || host.containerID == "" || host.status.Terminal()
	s.mu.Unlock()
	var ended helperEnded
	if gone {
		hr.UnlinkHelperSockets(slot.Host, ports)
		err = slots.MoveHelperSlot(ctx, slot.Run, slot.Incarnation, store.HelperRemoved, time.Now().UTC(), store.HelperStarting, store.HelperPlaced, store.HelperEnding)
	} else {
		var g HelperGuest
		var git HelperGit
		if g, err = hr.HelperGuest(ctx, slot.Host); err == nil {
			git, err = hr.HelperGit(ctx, slot.Host)
		}
		if err != nil {
			return helperEnded{}, err
		}
		ender := helperEnder{
			guest: g, git: git, slots: slots, limits: defaultHelperLimits, now: func() time.Time { return time.Now().UTC() },
			unlink: func(ports []uint32) { hr.UnlinkHelperSockets(slot.Host, ports) },
		}
		ended, err = ender.end(ctx, slot, []string{string(slot.Run)}, ports, discard)
	}
	if err != nil {
		return ended, err
	}
	hr.ForgetHelper(hr.HelperID(slot.Host, ref))
	s.mu.Lock()
	if host != nil && host.helpers > 0 {
		host.helpers--
	}
	s.mu.Unlock()
	return ended, nil
}

// leaveHelper reports whether r has a place beside a session, in that
// session's VM. A server that starts takes up no such run again: it holds
// the helper still where its guest answers, so that no process of it runs
// on with nothing watching, leaves its tree and its place as they are, and
// ends the run as interrupted.
func (s *Scheduler) leaveHelper(ctx context.Context, r *domain.Run) bool {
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
	if hr := s.cfg.Helpers; hr != nil {
		bounded, cancel := context.WithTimeout(ctx, defaultHelperLimits.Quiesce)
		g, guestErr := hr.HelperGuest(bounded, slot.Host)
		if guestErr == nil {
			guestErr = g.QuiesceHelper(bounded, guest.HelperRef{Run: string(slot.Run), Generation: slot.Generation, Incarnation: slot.Incarnation})
		}
		cancel()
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
