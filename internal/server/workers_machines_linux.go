//go:build linux

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/workeradmission"
	"github.com/3xDevOps/cloudfield/internal/workerlifecycle"
	"github.com/3xDevOps/cloudfield/internal/workerpoint"
	"github.com/3xDevOps/cloudfield/internal/workerrecovery"
)

const (
	// saveEvery is the time between two saves of a session on a joined
	// machine, the same as of the state disk of a session here.
	saveEvery = 10 * time.Minute
	// savesAtOnce bounds how much of a machine's link the saves take.
	savesAtOnce = 4
	// saveLimit ends one save, and lastSaveLimit all that is done to save a
	// machine's sessions before it is removed.
	saveLimit     = 10 * time.Minute
	lastSaveLimit = 2 * time.Minute
	// listLimit bounds one machine's list of its sandboxes, and settleEvery
	// is how soon a session another operation holds is asked for again.
	listLimit   = 30 * time.Second
	settleEvery = 250 * time.Millisecond
	// maxLeftOutLogged bounds what one save names of the work it left out.
	maxLeftOutLogged = 20
)

// errLeftOut is a save that kept what it can hold of a session, which has
// work of another kind.
var errLeftOut = errors.New("server: the session has work no save holds")

// savedSessions is what this process knows of its saves of sessions on
// joined machines beside what they kept: why the newest one did not keep
// all, and the pause a session was last saved under.
type savedSessions struct {
	mu     sync.Mutex
	text   map[domain.RunID]string
	paused map[domain.RunID]workerlifecycle.Pause
}

func (f *savedSessions) set(run domain.RunID, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if text == "" {
		delete(f.text, run)
		return
	}
	if f.text == nil {
		f.text = map[domain.RunID]string{}
	}
	f.text[run] = text
}

func (f *savedSessions) of(run domain.RunID) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text[run]
}

// under notes the pause run was saved under, and none for one saved running.
func (f *savedSessions) under(run domain.RunID, pause workerlifecycle.Pause) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.paused == nil {
		f.paused = map[domain.RunID]workerlifecycle.Pause{}
	}
	f.paused[run] = pause
}

func (f *savedSessions) keptUnder(run domain.RunID, pause workerlifecycle.Pause) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return pause != (workerlifecycle.Pause{}) && f.paused[run] == pause
}

// saveRunning saves the sessions on joined machines until ctx ends.
func (s *workerSessions) saveRunning(ctx context.Context) {
	trigger := workerpoint.Trigger{Every: saveEvery, AtOnce: savesAtOnce, Awake: s.toSave, Save: func(ctx context.Context, run domain.RunID) error {
		ctx, cancel := context.WithTimeout(ctx, saveLimit)
		defer cancel()
		return s.save(ctx, run)
	}}
	if err := trigger.Run(ctx); err != nil {
		slog.Error("server: the sessions on joined machines are not saved regularly", "error", err)
	}
}

// toSave is the sessions whose sandbox a worker shows as up now, but for
// one that was saved since it was paused. One out of reach is saved once
// its worker is back.
func (s *workerSessions) toSave(ctx context.Context) ([]workerpoint.Awake, error) {
	placed, err := s.db.WorkerPlacements(ctx)
	if err != nil {
		return nil, err
	}
	workers := map[string]bool{}
	for _, p := range placed {
		if p.State == store.WorkerPlaced && !s.removing.of(p.Worker) {
			workers[p.Worker] = true
		}
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		runs []workerpoint.Awake
	)
	for worker := range workers {
		wg.Go(func() {
			conn, _, reachErr := s.reach(ctx, worker)
			if reachErr != nil {
				return
			}
			listing, cancel := context.WithTimeout(ctx, listLimit)
			defer cancel()
			list, listErr := conn.List(listing)
			if listErr != nil {
				slog.Warn("server: a machine did not list its sessions to save", "machine", worker, "error", listErr)
				return
			}
			for _, vm := range list.GetVms() {
				run := domain.RunID(vm.GetRunId())
				p := placed[run]
				if p.State != store.WorkerPlaced || p.Worker != worker || p.Generation != vm.GetGeneration() || !vm.GetUnitActive() || vm.GetExited() {
					continue
				}
				if vm.GetPaused() {
					last, callErr := s.db.LastWorkerCall(ctx, run, p.Generation)
					if callErr == nil && s.saved.keptUnder(run, workerlifecycle.Pause{Generation: p.Generation, Call: last}) {
						continue
					}
				}
				mu.Lock()
				runs = append(runs, workerpoint.Awake{Run: run, Worker: worker})
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return runs, ctx.Err()
}

// save keeps the state disk and the checkout of run's sandbox. A save that
// gave way to another operation is no failure: the next round makes it.
func (s *workerSessions) save(ctx context.Context, run domain.RunID) error {
	whole := true
	copied, err := s.copyOf(ctx, run, func() { whole = false })
	if err != nil {
		return err
	}
	pause, err := s.lifecycle.Save(ctx, run, copied)
	switch {
	case err == nil:
		s.saved.under(run, pause)
		if s.saved.set(run, ""); !whole {
			s.saved.set(run, saveReason(errLeftOut))
		}
	case errors.Is(err, workerrecovery.ErrTooSoon), errors.Is(err, workerlifecycle.ErrState), errors.Is(err, context.Canceled):
	default:
		s.saved.set(run, saveReason(err))
	}
	return err
}

// copyOf copies run's checkout as SaveRunning does, and calls leftOut where
// it could not copy all.
func (s *workerSessions) copyOf(ctx context.Context, run domain.RunID, leftOut func()) (workerlifecycle.Copy, error) {
	r, err := s.db.GetRun(ctx, run)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, c artifact.Capture, state artifact.Digest) error {
		left, saveErr := s.saveFiles(ctx, r, c, state)
		if len(left) > 0 {
			slog.Info("server: a save of a session on a joined machine left work out", "session", run, "count", len(left), "left_out", strings.Join(left[:min(len(left), maxLeftOutLogged)], "; "))
			leftOut()
		}
		return saveErr
	}, nil
}

// saveReason is why a save failed, for every member who sees the session.
// The error itself, which can name a path of this server or of the machine,
// goes to the log.
func saveReason(err error) string {
	var short *disk.Shortage
	switch {
	case errors.Is(err, errLeftOut):
		return "Some of the session's work is of a kind a save cannot hold, such as changes inside a submodule."
	case errors.As(err, &short):
		return "The main server is short of disk space."
	case errors.Is(err, gitengine.ErrSnapshotStorageLimit):
		return "The session's changes are over the size limit of a save."
	case errors.Is(err, workeradmission.ErrNoLink):
		return "The machine does not answer."
	case errors.Is(err, context.DeadlineExceeded):
		return "The save took too long."
	}
	return "The save failed. The main server's log says why."
}

// lastSave is when the work of r on its machine was last kept here whole,
// nil before the first time, and why the newest save failed, if it did.
func (s *workerSessions) lastSave(ctx context.Context, r *domain.Run) (*time.Time, string) {
	engine := s.git()
	if engine == nil {
		return nil, ""
	}
	at, err := engine.LastSave(ctx, r)
	if err != nil {
		slog.Warn("server: read when a session was last saved", "session", r.ID, "error", err)
	}
	if err != nil || at.IsZero() {
		return nil, s.saved.of(r.ID)
	}
	return &at, s.saved.of(r.ID)
}

// removals is the machines a removal is under way of: none takes a session.
type removals struct {
	mu    sync.Mutex
	hosts map[string]bool
}

func (r *removals) begin(host string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.hosts[host] {
		return false
	}
	if r.hosts == nil {
		r.hosts = map[string]bool{}
	}
	r.hosts[host] = true
	return true
}

func (r *removals) end(host string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.hosts, host)
}

func (r *removals) of(host string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hosts[host]
}

// removalNote is what a removal changed before it withdrew the machine and
// did not put back yet, for the server that starts after one that stopped
// meanwhile: the mode the machine had, empty once it has it again, and the
// pause of each session that is not resumed.
type removalNote struct {
	Host   string                                 `json:"host"`
	Mode   domain.HostMode                        `json:"mode,omitempty"`
	Paused map[domain.RunID]workerlifecycle.Pause `json:"paused"`
}

func (s *workerSessions) removalPath(host string) string {
	return filepath.Join(filepath.Dir(s.packs.dir), "removals", host+".json")
}

func (s *workerSessions) noteRemoval(n removalNote) error {
	path := s.removalPath(n.Host)
	raw, err := json.Marshal(n)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o700)
	}
	if err == nil {
		err = selfupdate.WriteFileAtomic(path, raw)
	}
	if err != nil {
		return fmt.Errorf("server: note the removal of machine %s: %w", n.Host, err)
	}
	return nil
}

func (s *workerSessions) readRemoval(host string) (n removalNote, err error) {
	raw, err := os.ReadFile(s.removalPath(host))
	if err == nil {
		err = json.Unmarshal(raw, &n)
	}
	if err != nil {
		return n, fmt.Errorf("server: read the note of machine %s's removal: %w", host, err)
	}
	if n.Paused == nil {
		n.Paused = map[domain.RunID]workerlifecycle.Pause{}
	}
	return n, nil
}

func (s *workerSessions) forgetRemoval(host string) {
	if err := os.Remove(s.removalPath(host)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("server: forget the note of a machine's removal", "machine", host, "error", err)
	}
}

// machineGone removes the joined machine host on the word of by, whom the
// caller found to be a super admin: the one way a machine is declared gone.
//
// The machine takes no session from here on. Each of its sessions is
// paused, saved whole while it stands still, and held so until the end.
// Unless force is set, one that is not kept whole refuses the removal: the
// machine and its sessions are then put back as they were. With force it
// stays paused all the same, where the machine confirmed that. The machine's
// assignment is withdrawn, durably, before its row says it is gone.
func (s *workerSessions) machineGone(ctx context.Context, by domain.MemberID, p protocol.HostRemoveParams) (err error) {
	if s.fleet == nil {
		return errors.New("server: nothing here assigns joined machines")
	}
	id, host := p.HostID, domain.HostID(p.HostID)
	if !s.removing.begin(id) {
		return fmt.Errorf("%w: machine %s is being removed", store.ErrConflict, id)
	}
	defer s.removing.end(id)
	if err = s.mayRemove(ctx, host, by); err != nil {
		return err
	}
	h, err := s.db.GetHost(ctx, host)
	if err != nil {
		return err
	}
	var (
		mu   sync.Mutex
		held = map[domain.RunID]func(context.Context, bool) error{}
		note = removalNote{Host: id, Mode: h.Mode, Paused: map[domain.RunID]workerlifecycle.Pause{}}
	)
	// What an earlier removal changed and could not put back is still owed.
	if earlier, readErr := s.readRemoval(id); readErr == nil {
		if note.Paused = earlier.Paused; earlier.Mode != "" {
			note.Mode = earlier.Mode
		}
	} else if !errors.Is(readErr, fs.ErrNotExist) {
		return readErr
	}
	if err = s.noteRemoval(note); err != nil {
		return err
	}
	withdrawn := false
	defer func() {
		after := context.WithoutCancel(ctx)
		for run, let := range held {
			if letErr := let(after, !withdrawn); letErr != nil {
				slog.Warn("server: a session held for a removal is not resumed yet", "session", run, "error", letErr)
			}
		}
		if withdrawn {
			return
		}
		if undoErr := s.undoRemoval(after, note, true); undoErr != nil {
			slog.Warn("server: a machine that was not removed is not as it was yet", "machine", id, "error", undoErr)
		}
	}()
	off := domain.HostOff
	// One that was never turned on takes no session as it is, and could not
	// be set back.
	if h.Mode != off && h.Mode != domain.HostJoined {
		if _, err = s.db.UpdateHost(ctx, host, domain.HostChange{Mode: &off}, by, time.Now()); err != nil {
			return err
		}
	}

	saving, cancel := context.WithTimeout(ctx, lastSaveLimit)
	defer cancel()
	runs, open, err := s.settledOn(saving, id)
	if err != nil {
		return err
	}
	pausing := func(run domain.RunID) func(workerlifecycle.Pause) error {
		return func(pause workerlifecycle.Pause) error {
			mu.Lock()
			defer mu.Unlock()
			note.Paused[run] = pause
			return s.noteRemoval(note)
		}
	}
	unsaved := open
	var wg sync.WaitGroup
	slots := make(chan struct{}, savesAtOnce)
	for _, run := range runs {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			let, holdErr := s.holdSaved(saving, run, pausing(run))
			mu.Lock()
			defer mu.Unlock()
			if let != nil {
				held[run] = let
			}
			if holdErr != nil {
				slog.Info("server: a session is not kept whole before its machine is removed", "session", run, "error", holdErr)
				unsaved = append(unsaved, run)
			}
		})
	}
	wg.Wait()

	// No session came to the machine meanwhile, and who asks still may.
	again, open, err := s.sessionsOn(ctx, id)
	if err != nil {
		return err
	}
	for _, run := range append(again, open...) {
		if held[run] == nil && !slices.Contains(unsaved, run) {
			unsaved = append(unsaved, run)
		}
	}
	if err = s.mayRemove(ctx, host, by); err != nil {
		return err
	}
	if len(unsaved) > 0 && !p.Force {
		slices.Sort(unsaved)
		return s.unsaved(ctx, unsaved)
	}
	// Hold also confirms a pause by observation if the original reply
	// was lost. Only sessions without a hold need separate confirmation.
	for _, run := range unsaved {
		if held[run] != nil {
			continue
		}
		stopped, readErr := s.confirmedStop(ctx, run, host, 0)
		if readErr != nil {
			return readErr
		}
		if !stopped {
			if !p.PoweredOff || s.reached(ctx, host) {
				data, marshalErr := json.Marshal(map[string]string{"reason": protocol.ErrorReasonMachineRunning})
				if marshalErr != nil {
					return marshalErr
				}
				return &protocol.Error{Code: protocol.CodeInvalidState, Data: data, Message: "Power off the machine and confirm it’s off before removing it. Pausing it isn’t enough."}
			}
			break
		}
	}
	if err = s.fleet.Withdraw(ctx, id, time.Now(), true); err != nil {
		if _, _, kept, readErr := s.fleet.Withdrawn(id); readErr != nil || !kept {
			return fmt.Errorf("withdraw machine %s from this server's sessions: %w", host, errors.Join(err, readErr))
		}
	}
	withdrawn = true
	if err = s.db.RemoveHost(context.WithoutCancel(ctx), host, by, time.Now()); err != nil {
		return err
	}
	s.forgetRemoval(id)
	return nil
}

// holdSaved is workerlifecycle.Lifecycle.Hold of run with all of its work
// copied, asked again while another operation has the session.
func (s *workerSessions) holdSaved(ctx context.Context, run domain.RunID, pausing func(workerlifecycle.Pause) error) (func(context.Context, bool) error, error) {
	whole := true
	copied, err := s.copyOf(ctx, run, func() { whole = false })
	if err != nil {
		return nil, err
	}
	for {
		let, holdErr := s.lifecycle.Hold(ctx, run, pausing, func(ctx context.Context, c artifact.Capture, state artifact.Digest) error {
			if copyErr := copied(ctx, c, state); copyErr != nil {
				return copyErr
			}
			if !whole {
				return errLeftOut
			}
			return nil
		})
		if let != nil || !s.lifecycle.Busy(run) {
			return let, holdErr
		}
		select {
		case <-time.After(settleEvery):
		case <-ctx.Done():
			return nil, errors.Join(holdErr, ctx.Err())
		}
	}
}

// sessionsOn is the sessions whose sandbox is on machine, and open those
// whose sandbox may be: its create is under way, or left for the machine
// and nothing says what became of it.
func (s *workerSessions) sessionsOn(ctx context.Context, machine string) (runs, open []domain.RunID, err error) {
	placed, err := s.db.WorkerPlacements(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, run := range slices.Sorted(maps.Keys(placed)) {
		p := placed[run]
		if p.State != store.WorkerPlacing {
			if p.Worker == machine {
				runs = append(runs, run)
			}
			continue
		}
		r, reserved, readErr := s.placer.Reservation(string(run), p.Generation)
		if readErr != nil {
			return nil, nil, readErr
		}
		given, readErr := s.db.PlacedMachine(ctx, run)
		if readErr != nil {
			return nil, nil, readErr
		}
		if (reserved && r.Worker == machine || given == machine) && (s.lifecycle.Busy(run) || r.Create.State != "") {
			open = append(open, run)
		}
	}
	return runs, open, nil
}

// settledOn is sessionsOn once no create for machine is open, or ctx ended.
func (s *workerSessions) settledOn(ctx context.Context, machine string) (runs, open []domain.RunID, err error) {
	for {
		if runs, open, err = s.sessionsOn(context.WithoutCancel(ctx), machine); err != nil || len(open) == 0 {
			return runs, open, err
		}
		if _, err = s.lifecycle.Reconcile(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("server: settle the sessions a machine is making", "machine", machine, "error", err)
		}
		select {
		case <-time.After(settleEvery):
		case <-ctx.Done():
			return runs, open, nil
		}
	}
}

// undoRemoval puts back what n says a removal changed, each once: what is
// put back leaves the note, and the note goes with the last of it. The
// sessions are resumed only where the machine is linked.
func (s *workerSessions) undoRemoval(ctx context.Context, n removalNote, linked bool) error {
	if n.Mode != "" {
		h, err := s.db.GetHost(ctx, domain.HostID(n.Host))
		if err == nil && h.RemovedAt == nil && h.Mode == domain.HostOff && n.Mode != domain.HostOff {
			_, err = s.db.UpdateHost(ctx, h.ID, domain.HostChange{Mode: &n.Mode}, "", time.Now())
		}
		if err != nil {
			return err
		}
		n.Mode = ""
	}
	var left []error
	if linked {
		for run, pause := range n.Paused {
			if err := s.lifecycle.ResumeFrom(ctx, run, pause); err != nil {
				left = append(left, fmt.Errorf("resume session %s: %w", run, err))
				continue
			}
			delete(n.Paused, run)
		}
	}
	if len(n.Paused) == 0 {
		s.forgetRemoval(n.Host)
		return nil
	}
	return errors.Join(append(left, s.noteRemoval(n))...)
}

// settleRemovals ends the removals an earlier server began and did not
// end: one that had withdrawn its machine is finished, and any other is
// undone, its sessions on linked, the machine whose link opened, resumed.
func (s *workerSessions) settleRemovals(ctx context.Context, linked string) {
	files, err := os.ReadDir(filepath.Dir(s.removalPath("x")))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	for _, f := range files {
		host := strings.TrimSuffix(f.Name(), ".json")
		if linked != "" && host != linked {
			continue
		}
		// One that is under way has the machine, and none begins meanwhile.
		if host == f.Name() || !s.removing.begin(host) {
			continue
		}
		err = s.settleRemoval(ctx, host, host == linked)
		s.removing.end(host)
		if err != nil {
			slog.Warn("server: a removal an earlier server began is not settled yet", "machine", host, "error", err)
		}
	}
}

func (s *workerSessions) settleRemoval(ctx context.Context, host string, linked bool) error {
	n, err := s.readRemoval(host)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, _, withdrawn, readErr := s.fleet.Withdrawn(host); readErr != nil {
		return readErr
	} else if withdrawn {
		if err = s.db.RemoveHost(ctx, domain.HostID(host), "", time.Now()); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		s.forgetRemoval(host)
		return nil
	}
	return s.undoRemoval(ctx, n, linked)
}

// mayRemove is nil while host is still joined and by, where it is a member,
// is a super admin.
func (s *workerSessions) mayRemove(ctx context.Context, host domain.HostID, by domain.MemberID) error {
	h, err := s.db.GetHost(ctx, host)
	if err != nil {
		return err
	}
	if h.RemovedAt != nil {
		return store.ErrNotFound
	}
	if by == "" {
		return nil
	}
	m, err := s.db.GetMember(ctx, by)
	if err != nil {
		return err
	}
	if m.Role != domain.RoleSuperAdmin || m.Pending {
		return fmt.Errorf("%w: member %s is no longer a super admin", store.ErrConflict, by)
	}
	return nil
}

// unsaved is the refusal to remove a machine while the newest work of runs
// is on it alone.
func (s *workerSessions) unsaved(ctx context.Context, runs []domain.RunID) error {
	names := make([]string, 0, len(runs))
	for _, run := range runs {
		name, saved := string(run), "never saved"
		if r, err := s.db.GetRun(ctx, run); err == nil {
			if r.Title != "" {
				name = fmt.Sprintf("%q (%s)", r.Title, run)
			}
			if at, _ := s.lastSave(ctx, r); at != nil {
				saved = "last saved " + at.UTC().Format("2006-01-02 15:04 UTC")
			}
		}
		names = append(names, name+", "+saved)
	}
	data, err := json.Marshal(map[string]string{"reason": protocol.ErrorReasonUnsavedSessions})
	if err != nil {
		return err
	}
	return &protocol.Error{Code: protocol.CodeInvalidState, Data: data,
		Message: "the newest work of these sessions could not be saved from the machine, and is lost if you remove it: " + strings.Join(names, "; ")}
}
