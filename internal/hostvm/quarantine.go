package hostvm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// Quarantiner is the part of *vm.Host that moves a stopped VM aside
// whole. An engine without it quarantines no VM.
type Quarantiner interface {
	Quarantine(ctx context.Context, key, id string, bind func(instance string) error) error
}

var _ Quarantiner = (*vm.Host)(nil)

// MovedQuarantiner is the part of *vm.Host that goes on with a quarantine
// only where the VM is proven moved. An engine without it finishes none.
type MovedQuarantiner interface {
	QuarantineMoved(ctx context.Context, key, id string, bind func(instance string) error) error
}

var _ MovedQuarantiner = (*vm.Host)(nil)

// ErrQuarantineRefused is every refusal of a Quarantine that is proven to
// have changed nothing: the engine found no VM it could quarantine and
// nothing a quarantine left, and this machine has no binding of the ID,
// before or after. An error that does not wrap it may come from a
// quarantine that has begun, or from one this machine cannot tell.
var ErrQuarantineRefused = errors.New("hostvm: the quarantine changed nothing")

// quarantine is one quarantine of a run's VM: of which generation, and of
// which VM.
type quarantine struct {
	Run        string `json:"run"`
	Generation int64  `json:"generation"`
	// Instance is vm.Held.Instance of the VM, as the engine read it under
	// the VM's lock before it changed anything.
	Instance string `json:"instance"`
	// Moved says the engine answered that the VM's folder is in the
	// quarantine.
	Moved bool `json:"moved,omitempty"`
	// Done says FinishQuarantine forgot what this machine kept of the
	// generation.
	Done bool `json:"done,omitempty"`
}

// quarantines keeps every quarantine by its ID in quarantines.json beside
// the team's journal, written whole at every change. An ID names one VM
// for good: it is never bound again.
type quarantines struct {
	path string
	mu   sync.Mutex
}

func (r *quarantines) read() (map[string]quarantine, error) {
	of := map[string]quarantine{}
	data, err := os.ReadFile(r.path)
	if errors.Is(err, fs.ErrNotExist) {
		return of, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &of)
	}
	if err != nil {
		return nil, fmt.Errorf("read the VMs' quarantines: %w", err)
	}
	return of, nil
}

// of is the quarantine id, and false where there is none.
func (r *quarantines) of(id string) (quarantine, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, err := r.read()
	if err != nil {
		return quarantine{}, false, err
	}
	q, ok := all[id]
	return q, ok, nil
}

// moved is the quarantine that holds run's VM and has not ended, and
// false where there is none.
func (r *quarantines) moved(run string) (quarantine, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, err := r.read()
	if err != nil {
		return quarantine{}, false, err
	}
	for _, q := range all {
		if q.Run == run && q.Moved && !q.Done {
			return q, true, nil
		}
	}
	return quarantine{}, false, nil
}

// bind ties id to the VM v names. An id already bound answers nil only
// for that same VM, and changes nothing. One not yet bound is bound once
// first has let it, and not while another quarantine of the same
// generation of the run has not ended.
func (r *quarantines) bind(id string, v quarantine, first func() error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, err := r.read()
	if err != nil {
		return err
	}
	if bound, ok := all[id]; ok {
		if bound.Run != v.Run || bound.Generation != v.Generation || bound.Instance != v.Instance {
			return fmt.Errorf("the quarantine %s is not of this VM of session %s generation %d", id, v.Run, v.Generation)
		}
		return nil
	}
	for other, q := range all {
		if q.Run == v.Run && q.Generation == v.Generation && !q.Done {
			return fmt.Errorf("session %s generation %d is in the quarantine %s", v.Run, v.Generation, other)
		}
	}
	if err = first(); err != nil {
		return err
	}
	all[id] = v
	if err = writeWhole(r.path, all); err != nil {
		return fmt.Errorf("record the VMs' quarantines: %w", err)
	}
	return nil
}

// set changes the quarantine id, which is bound.
func (r *quarantines) set(id string, change func(*quarantine)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, err := r.read()
	if err != nil {
		return err
	}
	q, ok := all[id]
	if !ok {
		return fmt.Errorf("this machine has no quarantine %s", id)
	}
	change(&q)
	all[id] = q
	if err = writeWhole(r.path, all); err != nil {
		return fmt.Errorf("record the VMs' quarantines: %w", err)
	}
	return nil
}

// Quarantine moves the folder of the stopped VM that session run of team
// has here at exactly generation into the team's quarantine id, whole, as
// vm.Host.Quarantine does, with the engine's lock of the VM held
// throughout. The team is the caller's to name: no link is read, and a
// caller answers for having checked that team's order. Nothing is
// started, stopped, thawed, killed or removed, and nothing this machine
// keeps of the generation is given up: its recorded generation, the room
// its start held, its egress list, its streams and its disks all stay
// until FinishQuarantine.
//
// A session with no VM here, with one of another generation, one that is
// being made, is half made, is running or frozen, one whose removal has
// begun and one this machine cannot read are errors that change nothing.
// So is an id that is not one, and one bound to another VM. A refusal
// that left no claim and no binding wraps ErrQuarantineRefused.
//
// Before the engine changes anything, id is bound for good to the VM the
// engine read under its lock. Asked again, Quarantine goes on only over
// that VM, and answers nil once its folder is in the quarantine and no
// VM is under the session's name.
func (t *Teams) Quarantine(ctx context.Context, team teamkey.Key, run string, generation int64, id string) error {
	s, sc, engine, err := t.quarantining(team, run, generation, id)
	if err != nil {
		return err
	}
	standing := func() error {
		if left := s.standing(run, generation); left != nil {
			return left
		}
		last, ok, readErr := s.removed.of(run)
		if readErr != nil {
			return readErr
		}
		if ok && last.Generation == generation && !last.Done {
			return fmt.Errorf("session %s generation %d: the removal of its VM has begun", run, generation)
		}
		return nil
	}
	_, was, err := s.quarantined.of(id)
	if err != nil {
		return err
	}
	err = engine.Quarantine(ctx, sc.key(run), id, func(instance string) error {
		return s.quarantined.bind(id, quarantine{Run: run, Generation: generation, Instance: instance}, standing)
	})
	if err != nil {
		// A binding that failed to be written may be there all the same.
		if _, bound, readErr := s.quarantined.of(id); !was && !bound && readErr == nil && errors.Is(err, vm.ErrQuarantineRefused) {
			return fmt.Errorf("%w: %w", ErrQuarantineRefused, err)
		}
		return err
	}
	return s.quarantined.set(id, func(v *quarantine) { v.Moved = true })
}

// QuarantineMoved goes on with the quarantine id of generation of session
// run of team only where the VM is proven moved, and begins none. This
// machine's own record must bind id to exactly that session and
// generation, and the engine, with the VM's lock held, must find the
// folder of the instance that record names in the quarantine, none under
// the session's name and the VM's unit not up (vm.Host.QuarantineMoved).
// Only then is the move written down, as Quarantine does. Anything else
// is an error: nothing is bound, claimed or moved by it.
func (t *Teams) QuarantineMoved(ctx context.Context, team teamkey.Key, run string, generation int64, id string) error {
	s, sc, _, err := t.quarantining(team, run, generation, id)
	if err != nil {
		return err
	}
	engine, ok := t.engine.(MovedQuarantiner)
	if !ok {
		return errors.New("this machine's engine goes on with no quarantine")
	}
	q, ok, err := s.quarantined.of(id)
	switch {
	case err != nil:
		return err
	case !ok || q.Run != run || q.Generation != generation || q.Instance == "":
		return fmt.Errorf("session %s generation %d has no quarantine %s on this machine", run, generation, id)
	}
	err = engine.QuarantineMoved(ctx, sc.key(run), id, func(instance string) error {
		if instance != q.Instance {
			return fmt.Errorf("the quarantine %s does not hold the VM it was bound to", id)
		}
		return nil
	})
	if err != nil || q.Moved {
		return err
	}
	return s.quarantined.set(id, func(v *quarantine) { v.Moved = true })
}

// FinishQuarantine forgets what this machine keeps, beside the VM and its
// disks, of the generation whose VM the quarantine id of session run of
// team moved: its streams, its recorded generation, the room its start
// held and its egress list. It removes no file and drops no disk. A
// caller asks it only once the VM's folder and every disk of the
// generation are in the quarantine. Asked again, it changes nothing.
//
// It acts only on this machine's own record that Quarantine moved that
// VM under id: any other session, generation or id is an error. While
// generation is still the one recorded of run, the engine must find the
// moved folder bound to the same VM, no VM under the session's name and
// the VM's unit not up (vm.Host.QuarantineMoved): it begins no move.
// A later generation recorded since keeps its record, its room and its
// list. A create of the session at the engine is an error.
func (t *Teams) FinishQuarantine(ctx context.Context, team teamkey.Key, run string, generation int64, id string) error {
	s, sc, _, err := t.quarantining(team, run, generation, id)
	if err != nil {
		return err
	}
	// The finish begins no move, whatever this machine's record says.
	engine, ok := t.engine.(MovedQuarantiner)
	if !ok {
		return errors.New("this machine's engine goes on with no quarantine")
	}
	q, ok, err := s.quarantined.of(id)
	switch {
	case err != nil:
		return err
	case !ok || q.Run != run || q.Generation != generation:
		return fmt.Errorf("session %s generation %d has no quarantine %s on this machine", run, generation, id)
	case !q.Moved:
		return fmt.Errorf("session %s generation %d: the quarantine %s has not moved its VM", run, generation, id)
	case q.Done:
		return nil
	}
	making := fmt.Errorf("session %s: a VM is being made, and the quarantine %s forgets nothing meanwhile", run, id)
	s.mu.Lock()
	recorded, busy := s.gens.get(run), s.making[run]
	s.mu.Unlock()
	if busy {
		return making
	}
	if recorded == generation {
		err = engine.QuarantineMoved(ctx, sc.key(run), id, func(instance string) error {
			if instance != q.Instance {
				return fmt.Errorf("the quarantine %s does not hold the VM it was bound to", id)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if s.unlisten != nil {
		if err = s.unlisten(ctx, run, generation); err != nil {
			return fmt.Errorf("end the streams of session %s generation %d: %w", run, generation, err)
		}
	}
	s.mu.Lock()
	switch {
	case s.making[run] || s.gens.get(run) != recorded:
		err = making
	case recorded == generation:
		err = s.forgetLocked(run, generation)
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.quarantined.set(id, func(v *quarantine) { v.Done = true })
}

// quarantining is what a quarantine id of run of team at generation acts
// on.
func (t *Teams) quarantining(team teamkey.Key, run string, generation int64, id string) (*Service, scope, Quarantiner, error) {
	sc := scope{team}
	if !team.Valid() || !sc.fits(run) || generation < 1 {
		return nil, scope{}, nil, fmt.Errorf("no session %q of generation %d of team %q", run, generation, team)
	}
	if !vm.ValidQuarantine(id) {
		return nil, scope{}, nil, fmt.Errorf("session %s generation %d: the quarantine has no ID", run, generation)
	}
	engine, ok := t.engine.(Quarantiner)
	if !ok {
		return nil, scope{}, nil, errors.New("this machine's engine quarantines no VM")
	}
	s, err := t.service(team)
	if err != nil {
		return nil, scope{}, nil, err
	}
	return s, sc, engine, nil
}

// RunningReader is the part of *vm.Host that reads whether a VM runs.
type RunningReader interface {
	Running(ctx context.Context, key string) (bool, error)
}

var _ RunningReader = (*vm.Host)(nil)

// Running reads whether the VM that session run of team has here at
// exactly generation runs, as vm.Host.Running reads it. The team is the
// caller's to name: no link is read. It changes nothing, and opens no
// team's journal: a team with no call since this machine started is read
// from the files its journal is kept beside.
//
// False is only that VM, read whole and confirmed stopped. A session
// with no VM here, with one of another generation, one that is being
// made, one whose removal or quarantine has begun to take it, one that
// changed generation while it was read and one this machine cannot read
// are errors, and say neither.
func (t *Teams) Running(ctx context.Context, team teamkey.Key, run string, generation int64) (bool, error) {
	sc := scope{team}
	if !team.Valid() || !sc.fits(run) || generation < 1 {
		return false, fmt.Errorf("no session %q of generation %d of team %q", run, generation, team)
	}
	engine, ok := t.engine.(RunningReader)
	if !ok {
		return false, errors.New("this machine's engine reads no VM's unit")
	}
	if err := t.CheckGeneration(team, run, generation); err != nil {
		return false, err
	}
	running, err := engine.Running(ctx, sc.key(run))
	if err != nil {
		return false, err
	}
	// Read again: a VM made, removed or moved meanwhile is not the one read.
	return running, t.CheckGeneration(team, run, generation)
}

// StaleGenerationError means the machine's records rule out reading
// this generation, as distinct from a failure to read the records.
type StaleGenerationError struct{ error }

// CheckGeneration checks the machine's record of a team's VM without
// opening its call journal. A create, removal or quarantine in progress
// refuses the read. The caller checks again after reading the engine.
func (t *Teams) CheckGeneration(team teamkey.Key, run string, generation int64) error {
	sc := scope{team}
	if !team.Valid() || !sc.fits(run) || generation < 1 {
		return fmt.Errorf("no session %q of generation %d of team %q", run, generation, team)
	}
	dir := filepath.Join(t.dataDir, "teams", team.String(), "host")
	t.mu.Lock()
	s, closed := t.of[team], t.closed
	t.mu.Unlock()
	if closed {
		return errors.New("this machine's call service is closed")
	}
	removed, quarantined := &removals{path: filepath.Join(dir, "removals.json")}, &quarantines{path: filepath.Join(dir, "quarantines.json")}
	if s != nil {
		if left := s.standing(run, generation); left != nil {
			return &StaleGenerationError{left}
		}
		removed, quarantined = &s.removed, &s.quarantined
	} else {
		gens, err := openGenerations(filepath.Join(dir, "generations.json"))
		if err != nil {
			return err
		}
		if gens.get(run) != generation {
			return &StaleGenerationError{fmt.Errorf("session %s has no VM of generation %d that this machine made whole", run, generation)}
		}
	}
	last, begun, err := removed.of(run)
	if err != nil {
		return err
	}
	if begun && last.Generation == generation && !last.Done {
		return &StaleGenerationError{fmt.Errorf("session %s generation %d: the removal of its VM has begun", run, generation)}
	}
	all, err := quarantined.read()
	if err != nil {
		return err
	}
	for id, q := range all {
		if q.Run == run && q.Generation == generation {
			return &StaleGenerationError{fmt.Errorf("session %s generation %d: the quarantine %s has begun on its VM", run, generation, id)}
		}
	}
	return nil
}
