//go:build linux

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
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
	// saveLimit ends one save, and lastSaveLimit all the saves made before
	// a machine is removed.
	saveLimit     = 10 * time.Minute
	lastSaveLimit = 2 * time.Minute
	// pauseSaveLimit is how long a pause waits for the save before it.
	pauseSaveLimit = 20 * time.Second
)

// savedSessions is what this process knows of its saves of sessions on
// joined machines beside what they kept: why the newest one failed, until
// one succeeds, and which sessions were saved as they were paused and have
// run nothing since.
type savedSessions struct {
	mu     sync.Mutex
	text   map[domain.RunID]string
	asleep map[domain.RunID]bool
}

func (f *savedSessions) pause(run domain.RunID, saved bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !saved {
		delete(f.asleep, run)
		return
	}
	if f.asleep == nil {
		f.asleep = map[domain.RunID]bool{}
	}
	f.asleep[run] = true
}

func (f *savedSessions) keptAsleep(run domain.RunID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asleep[run]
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

// saveRunning saves the sessions on joined machines until ctx ends.
func (s *workerSessions) saveRunning(ctx context.Context) {
	trigger := workerpoint.Trigger{Every: saveEvery, AtOnce: savesAtOnce, Awake: s.awake, Save: func(ctx context.Context, run domain.RunID) error {
		ctx, cancel := context.WithTimeout(ctx, saveLimit)
		defer cancel()
		return s.save(ctx, run)
	}}
	if err := trigger.Run(ctx); err != nil {
		slog.Error("server: the sessions on joined machines are not saved regularly", "error", err)
	}
}

// awake is the sessions whose sandbox runs on a worker this server reaches
// now. A paused or stopped one was saved as it was paused or stopped, and
// one out of reach is saved once its worker is back.
func (s *workerSessions) awake(ctx context.Context) ([]domain.RunID, error) {
	placed, err := s.db.WorkerPlacements(ctx)
	if err != nil {
		return nil, err
	}
	var runs []domain.RunID
	for _, run := range slices.Sorted(maps.Keys(placed)) {
		p := placed[run]
		if p.State != store.WorkerPlaced {
			continue
		}
		if _, _, err = s.reach(ctx, p.Worker); err != nil {
			continue
		}
		last, _, callErr := s.db.WorkerCallStatus(ctx, run, p.Generation)
		if callErr != nil {
			return nil, callErr
		}
		if last.Op != "pause" && last.Op != "stop" {
			runs = append(runs, run)
		}
	}
	return runs, nil
}

// save keeps the state disk and the checkout of run's running sandbox. A
// save that gave way to another operation is no failure: the next round
// makes it.
func (s *workerSessions) save(ctx context.Context, run domain.RunID) error {
	engine := s.git()
	if engine == nil {
		return errors.New("server: the git engine is not started")
	}
	r, err := s.db.GetRun(ctx, run)
	if err != nil {
		return err
	}
	err = s.lifecycle.Save(ctx, run, func(ctx context.Context, c artifact.Capture) error {
		leftOut, saveErr := engine.SaveRunning(ctx, r, c)
		if len(leftOut) > 0 {
			slog.Info("server: a save of a session on a joined machine left work out", "session", run, "left_out", strings.Join(leftOut, "; "))
		}
		return saveErr
	})
	switch {
	case err == nil:
		s.saved.set(run, "")
	case errors.Is(err, workerlifecycle.ErrState), errors.Is(err, workerrecovery.ErrTooSoon), errors.Is(err, context.Canceled):
	default:
		s.saved.set(run, strings.Join(strings.Fields(err.Error()), " "))
	}
	return err
}

// saveThenPause saves run's sandbox, which answers no save once it is
// paused, and then pauses it, whether or not the save was made.
func (s *workerSessions) saveThenPause(ctx context.Context, run domain.RunID, pause func() error) error {
	limited, cancel := context.WithTimeout(ctx, pauseSaveLimit)
	saveErr := s.save(limited, run)
	cancel()
	if saveErr != nil {
		slog.Info("server: a session on a joined machine was not saved before its pause", "session", run, "error", saveErr)
	}
	err := pause()
	s.saved.pause(run, saveErr == nil && err == nil)
	return err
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

// machineGone removes the joined machine host on the word of by, whom the
// caller found to be a super admin: the one way a machine is declared gone.
// The newest work of its sessions is saved first, and unless force is set
// nothing changes while that of one cannot be. The machine's assignment is
// then withdrawn, durably, before its row says it is gone, so no session
// can start elsewhere while the machine might still be thawed.
func (s *workerSessions) machineGone(ctx context.Context, host domain.HostID, by domain.MemberID, force bool) error {
	if s.fleet == nil {
		return errors.New("server: nothing here assigns joined machines")
	}
	placed, err := s.db.WorkerPlacements(ctx)
	if err != nil {
		return err
	}
	maps.DeleteFunc(placed, func(_ domain.RunID, p store.WorkerPlacement) bool { return p.Worker != string(host) })
	if unsaved := s.saveAll(ctx, slices.Sorted(maps.Keys(placed))); len(unsaved) > 0 && !force {
		return s.unsaved(ctx, unsaved)
	}
	if err = s.fleet.Withdraw(ctx, string(host), time.Now()); err != nil {
		return fmt.Errorf("withdraw machine %s from this server's sessions: %w", host, err)
	}
	return s.db.RemoveHost(ctx, host, by, time.Now())
}

// saveAll saves runs and answers those whose newest work was not kept. A
// paused guest answers no save: its work is kept only where the save made
// just before its pause was.
func (s *workerSessions) saveAll(ctx context.Context, runs []domain.RunID) []domain.RunID {
	ctx, cancel := context.WithTimeout(ctx, lastSaveLimit)
	defer cancel()
	awake, err := s.awake(ctx)
	if err != nil {
		return runs
	}
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		failed []domain.RunID
	)
	slots := make(chan struct{}, savesAtOnce)
	for _, run := range runs {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			// Kept less than two minutes ago is kept.
			if slices.Contains(awake, run) {
				if saveErr := s.save(ctx, run); saveErr == nil || errors.Is(saveErr, workerrecovery.ErrTooSoon) {
					return
				}
			} else if s.saved.keptAsleep(run) {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			failed = append(failed, run)
		})
	}
	wg.Wait()
	slices.Sort(failed)
	return failed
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

// joinedLoss is WorkerReplace.Loss and Confirm for joined machines. A
// machine is lost only where a person removed it: its assignment is
// withdrawn and its row says it is gone. Neither follows from a link that
// does not answer, however long.
type joinedLoss struct {
	fleet MachineAssignments
	db    *store.DB
}

func (l joinedLoss) loss(ctx context.Context, src WorkerCreate) (time.Time, error) {
	at, withdrawn, err := l.fleet.Withdrawn(src.Worker)
	if err != nil {
		return time.Time{}, err
	}
	h, err := l.db.GetHost(ctx, domain.HostID(src.Worker))
	switch {
	case err != nil:
		return time.Time{}, fmt.Errorf("server: read machine %s: %w", src.Worker, err)
	case !withdrawn || h.RemovedAt == nil && h.LostAt == nil:
		return time.Time{}, fmt.Errorf("server: machine %s was not removed, and one that does not answer is not lost", src.Worker)
	}
	return at, nil
}

func (l joinedLoss) confirm(ctx context.Context, src, dst WorkerCreate, lostAt time.Time) error {
	at, err := l.loss(ctx, src)
	if err != nil {
		return err
	}
	if !at.Equal(lostAt) {
		return fmt.Errorf("server: machine %s was removed at another time than the replacement began on", src.Worker)
	}
	machine, err := l.db.PlacedMachine(ctx, domain.RunID(src.Session))
	switch {
	case err != nil:
		return err
	case dst.Session != src.Session || dst.Generation <= src.Generation || dst.Worker != machine:
		return fmt.Errorf("server: session %s is given to machine %q, not to %s", src.Session, machine, dst.Worker)
	}
	h, err := l.db.GetHost(ctx, domain.HostID(dst.Worker))
	if err == nil && (h.RemovedAt != nil || h.LostAt != nil) {
		err = errors.New("it was removed")
	}
	if err != nil {
		return fmt.Errorf("server: replace session %s on machine %s: %w", src.Session, dst.Worker, err)
	}
	return nil
}
