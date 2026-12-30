package fleetsession

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// The steps of a stage for one reserved create.
const (
	StageStep       = "stage"
	FreshStep       = "fresh"
	DiscardStep     = "discard"
	EnvironmentStep = "environment"
	DraftStep       = "draft"
)

var (
	// ErrStageRefused is every refusal of a step that names no create the
	// link's controller may stage disks for here.
	ErrStageRefused = errors.New("fleet sessions: stage refused")
	// ErrStageHeld is a discard for a session this machine has, had or
	// may have made a VM for. Nothing staged is removed for it: a VM's
	// disks leave with the VM, by a release.
	ErrStageHeld = errors.New("fleet sessions: the session's disks are held")
)

// Staged runs keep, which carries out one step of a stage for the create b
// names, for the controller of l, and returns keep's error. The worker
// calls Staged at commit and, for steps with images, before reading them.
//
// The team is l's, and b must name it. Staged waits the turn the session's
// creates, exports and releases take and keeps it until keep has returned,
// so no VM of the session is made or removed meanwhile. The session must
// have nothing on this machine: no record of the checks, no VM of the
// machine, and no record of b's generation having ended here. A discard
// that finds any of them, or cannot read one, is answered ErrStageHeld
// before keep runs: it removes only what was staged for a create that
// made nothing. Any other step is then refused.
//
// One create that is written down made nothing all the same: the one the
// machine refused, at its admit or at its turn, before it made a VM, which
// Create has the checks write down once the machine's record of calls
// holds the refusal. A discard for exactly that create is kept while the
// machine holds no VM of the session, and the checks then retire the
// create's record as a release does: the generation and its statement
// stay used, and no admission is answered for it. The same discard again
// is kept again. A create the machine failed, stopped during or never
// answered is not such a create.
//
// On a machine that also discards VMs that never started
// (DiscardUnstarted), a discard for the create of such a VM removes the VM
// with its disks, and keep does not run.
//
// A stage or a fresh checkout that this machine kept and is asked again,
// with the request it was asked then (StageRequest), is answered as kept
// without running keep, once the disks of exactly b's create read as
// complete and ready: the answer to the first may have been lost.
//
// A stage and a fresh checkout also need the machine to take a new VM for
// the team, as a create does: its limits are in force, the operator's
// documents refuse the team no new create, and its order at l's epoch is
// an assignment. A discard does not: a team that is withdrawn here still
// discards what it staged.
func (r *Residents) Staged(ctx context.Context, l *workercheck.Link, b hostvm.Binding, step string, keep func() error) error {
	ctx = WithLink(ctx, l)
	team, err := r.sessions.Team(ctx)
	kind, sandbox := vmkind.WorkerSandbox(b.Run)
	switch {
	case err != nil:
		return refused(err)
	case b.Team != team:
		return fmt.Errorf("%w: the create is not of this link's team", ErrStageRefused)
	case b.Run == "" || b.Generation < 1 || b.Create == "":
		return fmt.Errorf("%w: the request names no session, generation or create", ErrStageRefused)
	case sandbox || step == DraftStep:
		if kind != vmkind.Terminal || step != DraftStep && step != DiscardStep || !r.teams.WorkerSandboxes() {
			return fmt.Errorf("%w: invalid terminal stage", ErrStageRefused)
		}
	case step != StageStep && step != FreshStep && step != DiscardStep && step != EnvironmentStep:
		return fmt.Errorf("%w: no such step", ErrStageRefused)
	}
	leave, err := r.turn(ctx, team.String()+"/"+b.Run)
	if err != nil {
		return err
	}
	defer leave()
	if step == DraftStep && r.sessions.worker.Retired(l, b.Run, b.Generation) {
		return fmt.Errorf("%w: this terminal generation has ended", ErrStageRefused)
	}
	retire, err := r.unmade(ctx, l, b, step == DiscardStep)
	if err != nil {
		if step == DiscardStep {
			if done, discardErr := r.discardUnstarted(ctx, l, b); done {
				return discardErr
			}
			return fmt.Errorf("%w: %w", ErrStageHeld, err)
		}
		return fmt.Errorf("%w: %w", ErrStageRefused, err)
	}
	r.mu.Lock()
	kept := r.stages
	r.mu.Unlock()
	request, _ := ctx.Value(stageRequestKey{}).(string)
	// Checkout readiness says nothing about environment or draft disks.
	if kept == nil || step == EnvironmentStep || sandbox {
		request = ""
	}
	// A step this machine kept before, asked again as it was asked then, is
	// answered as kept once what it made is read as complete and ready.
	if step != DiscardStep && request != "" && kept.same(b, step, request) && kept.ready(ctx, b) == nil {
		return nil
	}
	if step != DiscardStep {
		if err = r.sessions.MayStart(l.Team); err == nil {
			err = r.sessions.worker.Standing(l)
		}
		if err == nil && !slices.ContainsFunc(r.sessions.worker.DialTargets(), func(t workercheck.DialTarget) bool {
			return t.Team == l.Team && !t.Withdrawn && t.Epoch == l.Epoch
		}) {
			err = errors.New("the team's serve order assigns it nothing new here")
		}
		if err != nil {
			return fmt.Errorf("%w: %w", ErrStageRefused, err)
		}
	}
	if err = keep(); err != nil {
		return err
	}
	if retire {
		if err = r.sessions.worker.Destroy(l, b.Run, b.Generation); err != nil {
			// The reason may name this machine's paths.
			slog.Warn("fleet sessions: the checks did not retire a create the machine refused", "team", l.Team, "session", b.Run, "generation", b.Generation, "error", err)
			return errors.New("fleet sessions: what was staged is discarded, and the create's record is not retired: ask again")
		}
	}
	if request == "" {
		return nil
	}
	// The step is kept whether or not its request could be written down:
	// one that could not is not answered from the record when asked again.
	if step == DiscardStep {
		err = kept.forget(b)
	} else {
		err = kept.record(b, step, request)
	}
	if err != nil {
		slog.Warn("fleet sessions: a stage step's request is not written down", "team", l.Team, "session", b.Run, "step", step, "error", err)
	}
	return nil
}

type stageRequestKey struct{}

// StageRequest is ctx for a step whose whole request, as it was asked,
// has digest: the binding, and the size and digest of each image the step
// brings. With it, and where BindStages was called, a stage or a fresh
// checkout that was kept and is asked again with the same digest, as when
// its answer was lost, is answered as kept without being carried out
// again. That needs the machine to read the disks of exactly that create
// as complete and ready now; a request with another digest, and one for
// disks that are not ready, is carried out as any other.
func StageRequest(ctx context.Context, digest string) context.Context {
	return context.WithValue(ctx, stageRequestKey{}, digest)
}

type stageStateKey struct{}

// StateOnly is ctx for a stage that brings a state disk of size bytes
// with digest and no checkout disk. What BindStages reads such a step's
// disks with finds them by StateOnlyOf: the create has no checkout yet,
// so its state disk alone is what the step made.
func StateOnly(ctx context.Context, size int64, digest [sha256.Size]byte) context.Context {
	return context.WithValue(ctx, stageStateKey{}, stagedState{size, digest})
}

type stagedState struct {
	size   int64
	digest [sha256.Size]byte
}

// StateOnlyOf is the state disk a step under ctx brings alone, and false
// for any other step.
func StateOnlyOf(ctx context.Context) (size int64, digest [sha256.Size]byte, ok bool) {
	state, ok := ctx.Value(stageStateKey{}).(stagedState)
	return state.size, state.digest, ok
}

// stages is the requests of the stage steps this machine kept, in dir,
// and what reads the disks of a create as complete and ready.
type stages struct {
	dir   string
	ready func(ctx context.Context, b hostvm.Binding) error
}

// BindStages has the machine write down, under dir, the request of each
// stage step it kept, so the same request again is answered from that
// record while ready returns nil for the step's create: ready reads the
// disks of exactly that create and nothing else, and is the machine's own
// (*workerdisks.Provider).Bound, or its StateStaged for a step that
// brought a state disk alone (StateOnlyOf). Without it every step is
// carried out.
func (r *Residents) BindStages(dir string, ready func(ctx context.Context, b hostvm.Binding) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stages = &stages{dir: dir, ready: ready}
}

// stageRecord is the requests kept for one create of a team's session,
// by step.
type stageRecord struct {
	Generation int64             `json:"generation"`
	Create     string            `json:"create"`
	Steps      map[string]string `json:"steps"`
}

var stagedRun = regexp.MustCompile(`^run-[0-9a-z]{1,58}$`)

// path is where the requests kept for b's session are, and an error for a
// session whose ID is no file name of this record.
func (k *stages) path(b hostvm.Binding) (string, error) {
	if !b.Team.Valid() || !stagedRun.MatchString(b.Run) {
		return "", errors.New("the session is not one a stage is written down for")
	}
	return filepath.Join(k.dir, b.Team.String(), b.Run+".json"), nil
}

func (k *stages) load(b hostvm.Binding) (stageRecord, error) {
	path, err := k.path(b)
	if err != nil {
		return stageRecord{}, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return stageRecord{}, err
	}
	var rec stageRecord
	if err = json.Unmarshal(raw, &rec); err != nil {
		return stageRecord{}, err
	}
	return rec, nil
}

// same reports whether step was kept for exactly b's create with request.
func (k *stages) same(b hostvm.Binding, step, request string) bool {
	rec, err := k.load(b)
	return err == nil && rec.Generation == b.Generation && rec.Create == b.Create && rec.Steps[step] == request
}

// record writes down that step was kept for b's create with request. The
// requests of another create of the session are dropped.
func (k *stages) record(b hostvm.Binding, step, request string) error {
	path, err := k.path(b)
	if err != nil {
		return err
	}
	rec, err := k.load(b)
	if err != nil || rec.Generation != b.Generation || rec.Create != b.Create {
		rec = stageRecord{Generation: b.Generation, Create: b.Create}
	}
	if rec.Steps == nil {
		rec.Steps = map[string]string{}
	}
	rec.Steps[step] = request
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return selfupdate.WriteFileAtomic(path, raw)
}

// forget drops what was written down for b's session.
func (k *stages) forget(b hostvm.Binding) error {
	path, err := k.path(b)
	if err != nil {
		return err
	}
	if err = os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// unmade is nil while this machine has made nothing for the session of b:
// the checks record no create of it for l's controller, none of b's
// generation ended here, and the machine holds no VM of the session,
// whoever made it. What cannot be read counts as made. The session's turn
// is held, and ctx carries l.
//
// For a discard, a record of exactly b's create that the checks wrote
// down as refused by the machine before it made a VM
// (workercheck.VMRecord.Unmade) is no create that made something, whether
// it stands or has ended. standing says such a record stands, for the
// discard to retire. The machine must still hold no VM of the session.
func (r *Residents) unmade(ctx context.Context, l *workercheck.Link, b hostvm.Binding, discard bool) (standing bool, err error) {
	nothing := func(record workercheck.VMRecord) bool {
		return discard && record.Unmade && record.Generation == b.Generation && record.Grant == b.Create
	}
	record, err := r.sessions.worker.VM(l, b.Run)
	if err == nil && discard && !record.Unmade && record.Generation == b.Generation && record.Grant == b.Create {
		// A refusal the machine's record holds and the checks do not, as
		// where this machine stopped between the two.
		if record.Call != "" {
			r.refusedUnmade(ctx, l, record, record.Call)
		}
		r.refusedUnmade(ctx, l, record, "create")
		record, err = r.sessions.worker.VM(l, b.Run)
	}
	switch {
	case err == nil && !nothing(record):
		return false, errors.New("the session has a create on this machine")
	case err != nil && !errors.Is(err, workercheck.ErrNoSuchSession):
		return false, errors.New("the session's record on this machine cannot be read")
	}
	standing = err == nil
	if !standing {
		switch record, err = r.sessions.worker.Ended(l, b.Run, b.Generation); {
		case err == nil && !nothing(record):
			return false, errors.New("the generation was made on this machine before")
		case err != nil && !errors.Is(err, workercheck.ErrNoSuchSession):
			return false, errors.New("what became of the generation here cannot be read")
		}
	}
	made, err := r.teams.Made(ctx, b.Run)
	switch {
	case err != nil:
		return false, errors.New("this machine cannot read the session's VM")
	case made != 0:
		return false, errors.New("the session has a VM on this machine")
	}
	return standing, nil
}
