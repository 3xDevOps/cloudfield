// Package hostvm is the Host service a host's agent serves to its primary:
// the numbered calls on session VMs, each written down by hostcall before
// the engine acts, and the list of the VMs the engine holds.
package hostvm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// Engine is the part of *vm.Host the service drives.
type Engine interface {
	Create(ctx context.Context, spec runtime.Spec) error
	Start(ctx context.Context, key string) error
	Stop(ctx context.Context, key string, grace time.Duration) error
	End(ctx context.Context, key string) error
	Save(ctx context.Context, key string) error
	Restore(ctx context.Context, key string) error
	Pause(ctx context.Context, key string) error
	Resume(ctx context.Context, key string) error
	Destroy(ctx context.Context, key string) error
	State(ctx context.Context, key string) (vm.VM, error)
	List(ctx context.Context) ([]vm.VM, error)
	Freeze(key string) (bool, error)
	Thaw(key string) error
	MemoryMiB(key string) (int64, error)
}

var _ Engine = (*vm.Host)(nil)

// Egress holds each VM's egress list for the host's proxy.
type Egress interface {
	Set(req *hostpb.EgressRequest) (int64, error)
	Remove(run string)
}

// Holds is the group freeze of the host's VMs and the holds that keep one
// VM frozen, which internal/hostfreeze keeps. Nil until it is wired: Group,
// hold and release are refused then.
type Holds interface {
	Group(ctx context.Context, req *hostpb.GroupRequest) (*hostpb.GroupReply, error)
	Hold(run string, generation int64, reason string) error
	Release(run string, generation int64, reason string) error
	// Of is run's hold: the generation it is about and its reasons.
	Of(run string) (generation int64, reasons []string)
	// Operation marks an engine operation as running until end is called:
	// the group freeze fences the network at once and freezes the VMs when
	// every operation has ended or run past its bound.
	Operation(kind string, bound time.Duration) (end func(), err error)
}

// holdReasons are the holds the primary sets; the host sets "memory" itself.
var holdReasons = map[string]bool{"admin": true, "ended": true, "unknown": true}

// runPattern is a run ID as the primary's store makes them, which is also
// a usable VM key.
var runPattern = regexp.MustCompile(`^run-[0-9a-z]{1,58}$`)

// Service answers the primary's Host calls.
type Service struct {
	hostpb.UnimplementedHostServer
	engine Engine
	egress Egress
	holds  Holds
	gens   *generations
	admit  room
	budget *admission
	gate   func(run string) (leave func(), err error)
	runner *hostcall.Runner
	// exact is set where every call acts only on the VM of the generation
	// it names: an end, a destroy or an egress list of another generation
	// changes nothing.
	exact bool
	// removed is the removal last begun of each run's VM.
	removed removals
	// quarantined is every quarantine of a VM this machine bound.
	quarantined quarantines
	// disks finds the disks bound to a create of a VM on disks; nil where
	// the machine binds none, and every such VM is refused.
	disks func(ctx context.Context, run string, generation int64, h *hostpb.HostSpec) (Bound, error)
	// stateDirs is what BindStateDirs set as the service was made.
	stateDirs bool
	// environments is what BindEnvironments set as the service was made.
	environments bool
	// unlisten ends the streams of a VM that is removed; nil where the
	// machine carries none, and then a VM with a home or sockets is
	// refused.
	unlisten func(ctx context.Context, run string, generation int64) error
	// home is the mounts of a sign-in's VM, which has a home and no disks;
	// nil where the machine carries no streams.
	home func(ctx context.Context, run string, generation int64, h *hostpb.HostSpec) ([]runtime.Mount, error)

	// mu orders an egress list's check of its generation and its keeping
	// with a destroy's dropping of the list and with every change of a
	// VM's generation. No engine call is made under it.
	mu sync.Mutex
	// making is the runs whose create is at the engine, and begun counts
	// the creates that reached it.
	making map[string]bool
	begun  uint64
}

// room is the admission as one Service spends it, under its own names for
// its runs.
type room interface {
	admit(run string) ([]byte, time.Time, error)
	spend(run string, token []byte) error
	created(run string)
	release(run string)
}

// opTimeout bounds one engine call, which runs on after its caller has
// gone, so that a guest whose setup never ends cannot hold its session's
// later calls, and the group freeze, for ever.
const opTimeout = 30 * time.Minute

// New opens the journal at journal and returns the service over engine;
// holds may be nil. measure is the machine as admit sees it. gate refuses
// every admit and create while it returns an error; a create holds what
// it returns until it has ended, so whoever shut the gate can tell a VM
// that is still being made from none.
func New(engine Engine, egress Egress, holds Holds, measure func() scheduler.MachineStatus, journal string, now time.Time, gate func(run string) (leave func(), err error)) (*Service, error) {
	budget := newAdmission(measure, time.Now)
	return newService(engine, egress, holds, budget, budget, journal, now, gate, false, nil)
}

func newService(engine Engine, egress Egress, holds Holds, admit room, budget *admission, journal string, now time.Time, gate func(run string) (leave func(), err error), exact bool, disks func(ctx context.Context, run string, generation int64, h *hostpb.HostSpec) (Bound, error)) (*Service, error) {
	s := &Service{engine: engine, egress: egress, holds: holds, admit: admit, budget: budget, gate: gate, exact: exact, disks: disks, making: map[string]bool{}}
	openJournal := hostcall.Open
	if exact {
		openJournal = hostcall.OpenApart
	}
	runner, err := openJournal(journal, s.do, now)
	if err != nil {
		return nil, err
	}
	if s.gens, err = openGenerations(filepath.Join(filepath.Dir(journal), "generations.json")); err != nil {
		return nil, errors.Join(err, runner.Close())
	}
	s.runner = runner
	s.removed.path = filepath.Join(filepath.Dir(journal), "removals.json")
	s.quarantined.path = filepath.Join(filepath.Dir(journal), "quarantines.json")
	return s, nil
}

// Reserve holds room for a VM of memoryBytes that is no session's, in the
// admission the sessions' starts share, until release is called. It
// refuses a VM the machine has no room for.
func (s *Service) Reserve(memoryBytes int64) (release func(), err error) {
	return s.budget.reserve(uint64(memoryBytes))
}

// Close closes the journal; later calls are refused.
func (s *Service) Close() error { return s.runner.Close() }

func (s *Service) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	// Only a team's service, whose calls are exact, has sign-ins.
	if run := req.GetRunId(); !runPattern.MatchString(run) && (!s.exact || !vmkind.IsSignIn(run)) {
		return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused, Error: fmt.Sprintf("no session %q", req.GetRunId())}, nil
	}
	return s.runner.Call(ctx, req), nil
}

func (s *Service) Egress(_ context.Context, req *hostpb.EgressRequest) (*hostpb.EgressReply, error) {
	if !runPattern.MatchString(req.GetRunId()) {
		return nil, fmt.Errorf("no session %q", req.GetRunId())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if generation := s.gens.get(req.GetRunId()); s.exact && req.GetGeneration() != generation {
		return nil, fmt.Errorf("session %s has a VM of generation %d on this machine, not %d", req.GetRunId(), generation, req.GetGeneration())
	}
	version, err := s.egress.Set(req)
	if err != nil {
		return nil, err
	}
	return &hostpb.EgressReply{Version: version}, nil
}

func (s *Service) Group(ctx context.Context, req *hostpb.GroupRequest) (*hostpb.GroupReply, error) {
	if s.holds == nil {
		return nil, errors.New("this host does not freeze its VMs as a group yet")
	}
	// A hold the agent wrote down and then stopped before it froze the VM
	// is applied before the group runs again.
	if req.GetAction() == "thaw" {
		vms, err := s.engine.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, v := range vms {
			if err = s.applyHolds(ctx, v.Key); err != nil {
				return nil, fmt.Errorf("the group stays frozen: %w", err)
			}
		}
	}
	return s.holds.Group(ctx, req)
}

func (s *Service) List(ctx context.Context, _ *hostpb.ListRequest) (*hostpb.ListReply, error) {
	// Read before the VMs: a VM whose mark is another once it is given was
	// made, destroyed or replaced while they were read, and is read again.
	before := s.gens.marks()
	vms, err := s.engine.List(ctx)
	if err != nil {
		return nil, err
	}
	reply := &hostpb.ListReply{}
	if s.holds != nil {
		group, groupErr := s.holds.Group(ctx, &hostpb.GroupRequest{Action: "state"})
		if groupErr != nil {
			return nil, groupErr
		}
		reply.GroupFrozen, reply.Fenced = group.GetFrozen(), group.GetFenced()
	}
	for _, v := range vms {
		st := s.listed(v)
		if s.gens.mark(v.Key) != before(v.Key) {
			if st, err = s.current(ctx, v.Key); err != nil {
				return nil, err
			}
			if st == nil {
				continue
			}
		}
		reply.Vms = append(reply.Vms, st)
	}
	return reply, nil
}

// readTries is how often a VM that changes as it is read is read again.
const readTries = 3

// current is run's VM as List gives it, with the generation and sequence
// of a record no create or destroy changed while the engine read it, and
// nil when the engine holds none. A VM that is made, destroyed or replaced
// as it is read is read again. One with no generation recorded is given
// only while no VM's record changes.
func (s *Service) current(ctx context.Context, run string) (*hostpb.VMState, error) {
	for range readTries {
		before := s.gens.mark(run)
		v, err := s.engine.State(ctx, run)
		if errors.Is(err, runtime.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if st := s.listed(v); s.gens.mark(run) == before {
			return st, nil
		}
	}
	return nil, fmt.Errorf("session %s's VM changed each time it was read; ask again", run)
}

// made is the generation of the VM run has on this machine: zero when the
// engine holds none and no create of it is running, whatever generation a
// create that made no VM recorded. A VM with no generation recorded is an
// error.
func (s *Service) made(ctx context.Context, run string) (int64, error) {
	for range readTries {
		s.mu.Lock()
		begun, making := s.begun, s.making[run]
		s.mu.Unlock()
		st, err := s.current(ctx, run)
		switch {
		case err != nil:
			return 0, err
		case st != nil && st.GetGeneration() == 0:
			return 0, fmt.Errorf("session %s has a VM of no recorded generation on this machine", run)
		case st != nil:
			return st.GetGeneration(), nil
		case making:
			return s.gens.get(run), nil
		}
		// A create that began since may have been at the engine, with no
		// VM to read yet, when the engine was asked.
		s.mu.Lock()
		quiet := s.begun == begun
		s.mu.Unlock()
		if quiet {
			return 0, nil
		}
	}
	return 0, fmt.Errorf("session %s's VM was being made each time it was read; ask again", run)
}

// listed is v as List gives it.
func (s *Service) listed(v vm.VM) *hostpb.VMState {
	st := s.vmState(v)
	st.Generation, st.Seq = s.position(v.Key)
	st.User, st.Env, st.WorkingDir, st.Sudo = v.User, v.Env, v.WorkingDir, v.Sudo
	return st
}

// do carries out one call the runner wrote down. The VM's state goes with
// every answer but destroy's, without its environment, user and working
// directory: the journal keeps answers, and the environment holds the
// session's secrets. The primary reads those from List.
func (s *Service) do(ctx context.Context, req *hostpb.CallRequest) *hostpb.CallReply {
	run := req.GetRunId()
	// A start admitted before the gate shut is refused at its create too,
	// so no VM appears on a machine that has said it takes none.
	if op := req.GetOp(); op == "admit" || op == "create" {
		leave, err := s.gate(run)
		if err != nil {
			return &hostpb.CallReply{Status: hostcall.StatusRefused, Error: err.Error()}
		}
		defer leave()
	}
	if req.GetOp() == "admit" {
		token, expires, err := s.admit.admit(s.start(req))
		if err != nil {
			return &hostpb.CallReply{Status: hostcall.StatusRefused, Error: s.words(err), RefusedClass: string(hostcall.ClassOf(err))}
		}
		return &hostpb.CallReply{Status: hostcall.StatusDone, Reservation: token, ReservationExpiresUnix: expires.Unix()}
	}
	opCtx, cancel := context.WithTimeout(ctx, opTimeout)
	err := s.declared(opCtx, req)
	cancel()
	reply := &hostpb.CallReply{Status: hostcall.StatusDone}
	var refused refusal
	switch {
	case errors.Is(err, errOtherGeneration):
		return reply
	case errors.As(err, &refused), errors.Is(err, vm.ErrGroupFrozen):
		return &hostpb.CallReply{Status: hostcall.StatusRefused, Error: s.words(err), RefusedClass: string(hostcall.ClassOf(err))}
	case err != nil:
		reply.Status, reply.Error = hostcall.StatusFailed, err.Error()
		slog.Warn("a call on a session VM failed", "session", run, "generation", req.GetGeneration(), "op", req.GetOp(), "error", err)
	}
	if req.GetOp() == "destroy" && err == nil {
		return reply
	}
	if v, stateErr := s.engine.State(ctx, run); stateErr == nil {
		reply.State = s.vmState(v)
		reply.State.Generation, reply.State.Seq = s.position(run)
	}
	return reply
}

// words is a refusal as its caller reads it, and as the journal keeps it.
// Where calls are exact the caller is a team's controller: it learns the
// class of a want of room, and that the machine cannot measure itself,
// and never the machine's figures, filesystems or paths.
func (s *Service) words(err error) string {
	class := hostcall.ClassOf(err)
	switch {
	case !s.exact:
	case class != "":
		return fmt.Sprintf("this machine has no room for another start (%s)", class)
	case errors.Is(err, errUnmeasured):
		return "this machine cannot measure the room it has for another start"
	}
	return err.Error()
}

// position is the generation of run's VM and the last call taken on it,
// which is the VM's only when that call is of the VM's generation.
func (s *Service) position(run string) (generation, seq int64) {
	generation = s.gens.get(run)
	if s.exact {
		return generation, s.runner.LastOf(run, generation)
	}
	if lastGeneration, lastSeq := s.runner.Last(run); lastGeneration == generation {
		seq = lastSeq
	}
	return generation, seq
}

// declared runs op, telling the group freeze of the operations that need
// the VM's monitor to answer, with the longest each runs.
func (s *Service) declared(ctx context.Context, req *hostpb.CallRequest) error {
	run, kind := req.GetRunId(), req.GetOp()
	// A primary that has moved the session to a newer generation still
	// ends and destroys the VM of the older one; any other call of another
	// generation would run, freeze or thaw the wrong VM.
	switch kind {
	case "create":
	case "end", "destroy":
		if s.exact && req.GetGeneration() != s.gens.get(run) {
			s.admit.release(s.start(req))
			return errOtherGeneration
		}
	default:
		if generation := s.gens.get(run); generation != 0 && req.GetGeneration() != generation {
			return refusal{fmt.Errorf("session %s has a VM of generation %d on this machine, not %d", run, generation, req.GetGeneration())}
		}
	}
	// Before the boot holds or gives up any room: a first boot of another
	// generation would do both under a generation that is not the call's.
	if first, ok := ctx.Value(firstBootKey{}).(firstBoot); ok && kind == "boot" && first.generation != req.GetGeneration() {
		return refusal{fmt.Errorf("session %s's first boot is of generation %d, not this call's %d", run, first.generation, req.GetGeneration())}
	}
	if later, ok := ctx.Value(laterBootKey{}).(laterBoot); ok && kind == "boot" && later.generation != req.GetGeneration() {
		return refusal{fmt.Errorf("session %s's boot is of generation %d, not this call's %d", run, later.generation, req.GetGeneration())}
	}
	var bound time.Duration
	switch kind {
	case "create":
		bound = opTimeout
	case "boot":
		bound = vm.BootBound
	case "restore":
		bound = vm.RestoreBound
	case "pause":
		bound = vm.PauseBound
	case "resume":
		bound = vm.ResumeBound
	case "stop":
		bound = vm.StopBound
	case "destroy":
		bound = vm.DestroyBound
	case "save":
		memory, err := s.engine.MemoryMiB(run)
		if err != nil {
			return err
		}
		bound = vm.SaveBound(memory)
	}
	if err := s.heldRefusal(run, kind); err != nil {
		return err
	}
	if s.holds != nil && bound > 0 {
		end, err := s.holds.Operation(kind, bound)
		if err != nil {
			return err
		}
		defer end()
	}
	return s.op(ctx, req)
}

// held is the reasons run's VM is held, which are those of a hold about
// its own generation.
func (s *Service) held(run string) []string {
	if s.holds == nil {
		return nil
	}
	generation, reasons := s.holds.Of(run)
	if generation != s.gens.get(run) {
		return nil
	}
	return reasons
}

// heldRefusal refuses a call that would run a held VM's guest. A save
// thaws the VM only to take it down; end and destroy kill it.
func (s *Service) heldRefusal(run, op string) error {
	switch op {
	case "boot", "restore", "resume", "pause", "stop":
		if reasons := s.held(run); len(reasons) > 0 {
			return refusal{fmt.Errorf("session %s is held (%s): it runs only once every hold is released", run, strings.Join(reasons, ", "))}
		}
	}
	return nil
}

// start names the start a call is about in the admission: its run, and
// its generation too where calls are exact, so that an end of one
// generation never gives up the room another was admitted.
func (s *Service) start(req *hostpb.CallRequest) string {
	if s.exact {
		return req.GetRunId() + "/" + strconv.FormatInt(req.GetGeneration(), 10)
	}
	return req.GetRunId()
}

// errOtherGeneration answers an end or a destroy that names a generation
// this machine has no VM of: it is done, and nothing was there.
var errOtherGeneration = errors.New("no VM of that generation")

// refusal is a call the host does not carry out at all.
type refusal struct{ error }

func (r refusal) Unwrap() error { return r.error }

func (s *Service) op(ctx context.Context, req *hostpb.CallRequest) error {
	run, start := req.GetRunId(), s.start(req)
	switch req.GetOp() {
	case "create":
		spec, err := s.asked(ctx, req)
		if err != nil {
			return refusal{err}
		}
		list := req.GetSpec().GetEgressList()
		// A VM that exists keeps its generation, its list and the room its
		// own create spent: this create is refused before it spends any.
		if _, err = s.engine.State(ctx, run); err == nil {
			return fmt.Errorf("session %s already has a VM on this machine", run)
		} else if !errors.Is(err, runtime.ErrNotFound) {
			return err
		}
		if still, guarded := ctx.Value(guardKey{}).(func() error); guarded {
			if err = still(); err != nil {
				s.admit.release(start)
				if endErr := s.unheard(ctx, req); endErr != nil {
					return endErr
				}
				return refusal{err}
			}
		}
		if err = s.admit.spend(start, req.GetReservation()); err != nil {
			if endErr := s.unheard(ctx, req); endErr != nil {
				return endErr
			}
			return refusal{err}
		}
		if spec.WorktreeHostPath != "" {
			ctx = vm.OnOwnDisks(ctx)
		}
		// The generation is recorded first, so a VM the agent stops in the
		// middle of making is still named by the create that made it. A
		// list kept under another generation is not this VM's.
		s.mu.Lock()
		if s.exact && s.gens.get(run) != req.GetGeneration() {
			s.egress.Remove(run)
		}
		if err = s.gens.set(run, req.GetGeneration()); err == nil {
			s.making[run] = true
			s.begun++
		}
		s.mu.Unlock()
		if err == nil {
			if s.exact && req.GetGeneration() > 0 {
				ctx = vm.WithWorkerGeneration(ctx, req.GetGeneration())
			}
			err = s.engine.Create(ctx, spec)
			s.mu.Lock()
			delete(s.making, run)
			s.mu.Unlock()
		}
		if err != nil {
			s.admit.release(start)
			return err
		}
		s.admit.created(start)
		if list != nil {
			_, err = s.egress.Set(list)
		}
		return err
	case "boot":
		defer s.admit.release(start)
		return s.engine.Start(ctx, run)
	case "stop":
		return s.engine.Stop(ctx, run, -1)
	case "save":
		// A save that fails runs the guest again, held or not, and may
		// have run past the call's deadline.
		if err := s.engine.Save(ctx, run); err != nil {
			return errors.Join(err, s.applyHolds(context.WithoutCancel(ctx), run))
		}
		return nil
	case "restore":
		return s.engine.Restore(ctx, run)
	case "pause":
		if s.exact && req.GetGeneration() > 0 && s.gens.get(run) == req.GetGeneration() {
			ctx = vm.WithWorkerGeneration(ctx, req.GetGeneration())
		}
		return s.engine.Pause(ctx, run)
	case "resume":
		return s.engine.Resume(ctx, run)
	case "end":
		s.admit.release(start)
		err := s.engine.End(ctx, run)
		if err == nil {
			s.egress.Remove(run)
		}
		return err
	case "destroy":
		s.admit.release(start)
		// A destroy thaws the VM to stop it; a held one is killed first.
		if len(s.held(run)) > 0 {
			if err := s.engine.End(ctx, run); err != nil {
				return err
			}
		}
		// Before the VM goes: a destroy that fails is asked again, and
		// ends streams that are ended already.
		if s.unlisten != nil {
			if err := s.unlisten(ctx, run, req.GetGeneration()); err != nil {
				return err
			}
		}
		if err := s.engine.Destroy(ctx, run); err != nil {
			return err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.egress.Remove(run)
		return s.gens.set(run, 0)
	case "hold", "release":
		if s.holds == nil {
			break
		}
		if !holdReasons[req.GetHoldReason()] {
			return refusal{fmt.Errorf("no hold reason %q: the primary holds a VM for admin, ended or unknown", req.GetHoldReason())}
		}
		if req.GetOp() == "hold" {
			if err := s.holds.Hold(run, req.GetGeneration(), req.GetHoldReason()); err != nil {
				return err
			}
		} else if err := s.holds.Release(run, req.GetGeneration(), req.GetHoldReason()); err != nil {
			return err
		}
		return s.applyHolds(ctx, run)
	}
	return refusal{fmt.Errorf("this host does not take %s calls yet", req.GetOp())}
}

// applyHolds freezes run's VM while it is held and thaws it once it is not.
func (s *Service) applyHolds(ctx context.Context, run string) error {
	v, err := s.engine.State(ctx, run)
	if errors.Is(err, runtime.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	switch held := len(s.held(run)) > 0; {
	case held && v.UnitActive && !v.Frozen:
		_, err = s.engine.Freeze(run)
	case !held && v.Frozen:
		err = s.engine.Thaw(run)
	}
	return err
}

func (s *Service) vmState(v vm.VM) *hostpb.VMState {
	st := &hostpb.VMState{
		RunId: v.Key, Partial: v.Partial, Booted: v.Booted, Exited: v.Exited, Saved: v.Saved, Snapshot: v.Snapshot,
		UnitActive: v.UnitActive, Frozen: v.Frozen, Boots: int32(v.Boots), ExitCode: int32(v.ExitCode), Paused: v.Paused,
		Booting: v.Booting, Image: v.Image, Fingerprint: v.Fingerprint, MountTargets: v.MountTargets,
	}
	if s.stateDirs {
		st.Wake = v.WakeCount
	}
	st.Holds = s.held(v.Key)
	return st
}

type guardKey struct{}

// Guarded is ctx for a Call that makes a VM only while still returns nil.
// The create asks it once it has waited its turn and passed the machine's
// gate, just before it spends its admission and makes the VM: an error
// refuses the create and gives up the room it was admitted.
func Guarded(ctx context.Context, still func() error) context.Context {
	return context.WithValue(ctx, guardKey{}, still)
}

// Takes refuses the VM a create of session run at generation asks for
// with h, as that create would, before anything is held or made for it.
func Takes(run string, generation int64, h *hostpb.HostSpec) error {
	_, err := asked(run, generation, h)
	return err
}

// asked is the VM a create of run at generation asks for with h.
func asked(run string, generation int64, h *hostpb.HostSpec) (runtime.Spec, error) {
	spec, err := sessionSpec(run, h)
	if err != nil {
		return runtime.Spec{}, err
	}
	if list := h.GetEgressList(); list != nil && (list.GetRunId() != run || list.GetGeneration() != generation) {
		return runtime.Spec{}, fmt.Errorf("the egress list is for session %q generation %d, not this create's %q generation %d",
			list.GetRunId(), list.GetGeneration(), run, generation)
	}
	return spec, nil
}

// sessionSpec is the engine's spec for run's VM. Every path in it is the
// host's own: the primary sends kinds, never a path on this machine.
func sessionSpec(run string, h *hostpb.HostSpec) (runtime.Spec, error) {
	spec, err := plainSpec(run, h)
	if err != nil {
		return runtime.Spec{}, err
	}
	if got := spec.Env[coordtransport.RunIDEnv]; got != run {
		return runtime.Spec{}, fmt.Errorf("%s is %q, not the session's %q", coordtransport.RunIDEnv, got, run)
	}
	return spec, spec.Validate()
}

// plainSpec is the engine's spec for a VM that needs nothing this machine
// holds or carries for it.
func plainSpec(run string, h *hostpb.HostSpec) (runtime.Spec, error) {
	if h == nil {
		return runtime.Spec{}, errors.New("a create carries the VM's spec")
	}
	for _, k := range []struct {
		kind string
		set  bool
	}{
		{"an image staged by its digest", h.GetImageDigest() != ""},
		{"sockets", len(h.GetSockets()) > 0},
		{"a home", len(h.GetHome()) > 0},
		{"checkouts", len(h.GetCheckouts()) > 0},
		{"a cache", h.GetCache()},
		{"a state disk", h.GetStateDisk()},
		{"directories of a state disk", len(h.GetStateDirs()) > 0},
		{"program disks", len(h.GetPrograms()) > 0},
	} {
		if k.set {
			return runtime.Spec{}, fmt.Errorf("this host does not take a VM with %s yet", k.kind)
		}
	}
	env := map[string]string{}
	for i, kv := range h.GetEnv() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			// The entry may be a secret: it is not repeated.
			return runtime.Spec{}, fmt.Errorf("environment entry %d is not KEY=value", i+1)
		}
		env[k] = v
	}
	return runtime.Spec{
		Image: h.GetImage(), Env: env, WorkingDir: h.GetWorkingDir(), Command: h.GetCommand(), TTY: h.GetTty(),
		SetupScript: h.GetSetupScript(), NestedDocker: h.GetNestedDocker(), Egress: h.GetEgress(), Sudo: h.GetSudo(),
		SecretEnv: h.GetSecretEnv(), CPULimit: h.GetCpuLimit(), MemoryLimitBytes: h.GetMemoryLimitBytes(),
		PidsLimit: h.GetPidsLimit(), User: h.GetUser(), CreationKey: run, Fingerprint: h.GetFingerprint(),
	}, nil
}

type pauseReader interface {
	CheckPause(context.Context, string, int64, func(time.Time) (bool, error)) (bool, error)
}

// CheckPause samples the pause while Resume is excluded. The callback must
// not call back into the VM. A result cannot authorize a later operation.
func (s *Service) CheckPause(ctx context.Context, run string, generation int64, check func(time.Time) (bool, error)) (bool, error) {
	reader, ok := s.engine.(pauseReader)
	if !ok || !s.exact || generation <= 0 {
		return false, nil
	}
	s.mu.Lock()
	making := s.making[run]
	before := s.gens.mark(run)
	s.mu.Unlock()
	if making {
		return false, nil
	}
	if before.generation != generation {
		return false, nil
	}
	return reader.CheckPause(ctx, run, generation, func(since time.Time) (bool, error) {
		if since.IsZero() || since.After(time.Now()) || s.gens.mark(run) != before {
			return false, nil
		}
		accepted, err := check(since)
		return accepted && err == nil && ctx.Err() == nil && s.gens.mark(run) == before, err
	})
}
