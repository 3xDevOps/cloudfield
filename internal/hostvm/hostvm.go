// Package hostvm is the Host service a host's agent serves to its primary:
// the numbered calls on session VMs, each written down by hostcall before
// the engine acts, and the list of the VMs the engine holds.
package hostvm

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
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
	Of(run string) []string
	// Busy marks an engine operation on run as running until done is
	// called: the group freeze fences the network at once and freezes the
	// VMs only once no operation runs.
	Busy(run string) (done func())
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
	admit  *admission
	runner *hostcall.Runner
}

// opTimeout bounds one engine call, which runs on after its caller has
// gone, so that a guest whose setup never ends cannot hold its session's
// later calls, and the group freeze, for ever.
const opTimeout = 30 * time.Minute

// New opens the journal at journal and returns the service over engine;
// holds may be nil. measure is the machine as admit sees it.
func New(engine Engine, egress Egress, holds Holds, measure func() scheduler.MachineStatus, journal string, now time.Time) (*Service, error) {
	s := &Service{engine: engine, egress: egress, holds: holds, admit: newAdmission(measure, time.Now)}
	runner, err := hostcall.Open(journal, s.do, now)
	if err != nil {
		return nil, err
	}
	if s.gens, err = openGenerations(filepath.Join(filepath.Dir(journal), "generations.json")); err != nil {
		return nil, errors.Join(err, runner.Close())
	}
	s.runner = runner
	return s, nil
}

// Close closes the journal; later calls are refused.
func (s *Service) Close() error { return s.runner.Close() }

func (s *Service) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	if !runPattern.MatchString(req.GetRunId()) {
		return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused, Error: fmt.Sprintf("no session %q", req.GetRunId())}, nil
	}
	return s.runner.Call(ctx, req), nil
}

func (s *Service) Egress(_ context.Context, req *hostpb.EgressRequest) (*hostpb.EgressReply, error) {
	if !runPattern.MatchString(req.GetRunId()) {
		return nil, fmt.Errorf("no session %q", req.GetRunId())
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
	return s.holds.Group(ctx, req)
}

func (s *Service) List(ctx context.Context, _ *hostpb.ListRequest) (*hostpb.ListReply, error) {
	vms, err := s.engine.List(ctx)
	if err != nil {
		return nil, err
	}
	reply := &hostpb.ListReply{}
	if s.holds != nil {
		group, err := s.holds.Group(ctx, &hostpb.GroupRequest{Action: "state"})
		if err != nil {
			return nil, err
		}
		reply.GroupFrozen, reply.Fenced = group.GetFrozen(), group.GetFenced()
	}
	for _, v := range vms {
		st := s.vmState(v)
		st.Generation, st.Seq = s.position(v.Key)
		st.User, st.Env, st.WorkingDir, st.Sudo = v.User, v.Env, v.WorkingDir, v.Sudo
		reply.Vms = append(reply.Vms, st)
	}
	return reply, nil
}

// do carries out one call the runner wrote down. The VM's state goes with
// every answer but destroy's, without its environment, user and working
// directory: the journal keeps answers, and the environment holds the
// session's secrets. The primary reads those from List.
func (s *Service) do(ctx context.Context, req *hostpb.CallRequest) *hostpb.CallReply {
	run := req.GetRunId()
	if s.holds != nil {
		defer s.holds.Busy(run)()
	}
	if req.GetOp() == "admit" {
		token, expires, err := s.admit.admit(run)
		if err != nil {
			return &hostpb.CallReply{Status: hostcall.StatusRefused, Error: err.Error()}
		}
		return &hostpb.CallReply{Status: hostcall.StatusDone, Reservation: token, ReservationExpiresUnix: expires.Unix()}
	}
	opCtx, cancel := context.WithTimeout(ctx, opTimeout)
	err := s.op(opCtx, req)
	cancel()
	reply := &hostpb.CallReply{Status: hostcall.StatusDone}
	var refused refusal
	switch {
	case errors.As(err, &refused), errors.Is(err, vm.ErrGroupFrozen):
		return &hostpb.CallReply{Status: hostcall.StatusRefused, Error: err.Error()}
	case err != nil:
		reply.Status, reply.Error = hostcall.StatusFailed, err.Error()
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

// position is the generation of run's VM and the last call taken on it,
// which is the VM's only when that call is of the VM's generation.
func (s *Service) position(run string) (generation, seq int64) {
	generation = s.gens.get(run)
	if lastGeneration, lastSeq := s.runner.Last(run); lastGeneration == generation {
		seq = lastSeq
	}
	return generation, seq
}

// refusal is a call the host does not carry out at all.
type refusal struct{ error }

func (s *Service) op(ctx context.Context, req *hostpb.CallRequest) error {
	run := req.GetRunId()
	switch req.GetOp() {
	case "create":
		spec, err := sessionSpec(run, req.GetSpec())
		if err != nil {
			return refusal{err}
		}
		list := req.GetSpec().GetEgressList()
		if list != nil && (list.GetRunId() != run || list.GetGeneration() != req.GetGeneration()) {
			return refusal{fmt.Errorf("the egress list is for session %q generation %d, not this create's %q generation %d",
				list.GetRunId(), list.GetGeneration(), run, req.GetGeneration())}
		}
		// A VM that exists keeps its generation, its list and the room its
		// own create spent: this create is refused before it spends any.
		if _, err = s.engine.State(ctx, run); err == nil {
			return fmt.Errorf("session %s already has a VM on this machine", run)
		} else if !errors.Is(err, runtime.ErrNotFound) {
			return err
		}
		if err = s.admit.spend(run, req.GetReservation()); err != nil {
			return refusal{err}
		}
		// The generation is recorded first, so a VM the agent stops in the
		// middle of making is still named by the create that made it.
		if err = s.gens.set(run, req.GetGeneration()); err == nil {
			err = s.engine.Create(ctx, spec)
		}
		if err != nil {
			s.admit.release(run)
			return err
		}
		s.admit.created(run)
		if list != nil {
			_, err = s.egress.Set(list)
		}
		return err
	case "boot":
		defer s.admit.release(run)
		return s.engine.Start(ctx, run)
	case "stop":
		return s.engine.Stop(ctx, run, -1)
	case "save":
		return s.engine.Save(ctx, run)
	case "restore":
		return s.engine.Restore(ctx, run)
	case "pause":
		return s.engine.Pause(ctx, run)
	case "resume":
		return s.engine.Resume(ctx, run)
	case "end":
		s.admit.release(run)
		err := s.engine.End(ctx, run)
		if err == nil {
			s.egress.Remove(run)
		}
		return err
	case "destroy":
		s.admit.release(run)
		if err := s.engine.Destroy(ctx, run); err != nil {
			return err
		}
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
			return s.holds.Hold(run, req.GetGeneration(), req.GetHoldReason())
		}
		return s.holds.Release(run, req.GetGeneration(), req.GetHoldReason())
	}
	return refusal{fmt.Errorf("this host does not take %s calls yet", req.GetOp())}
}

func (s *Service) vmState(v vm.VM) *hostpb.VMState {
	st := &hostpb.VMState{
		RunId: v.Key, Partial: v.Partial, Booted: v.Booted, Exited: v.Exited, Saved: v.Saved, Snapshot: v.Snapshot,
		UnitActive: v.UnitActive, Frozen: v.Frozen, Boots: int32(v.Boots), ExitCode: int32(v.ExitCode), Paused: v.Paused,
		Booting: v.Booting, Image: v.Image, Fingerprint: v.Fingerprint, MountTargets: v.MountTargets,
	}
	if s.holds != nil {
		st.Holds = s.holds.Of(v.Key)
	}
	return st
}

// sessionSpec is the engine's spec for run's VM. Every path in it is the
// host's own: the primary sends kinds, never a path on this machine.
func sessionSpec(run string, h *hostpb.HostSpec) (runtime.Spec, error) {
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
	if env[coordtransport.RunIDEnv] != run {
		return runtime.Spec{}, fmt.Errorf("%s is %q, not the session's %q", coordtransport.RunIDEnv, env[coordtransport.RunIDEnv], run)
	}
	spec := runtime.Spec{
		Image: h.GetImage(), Env: env, WorkingDir: h.GetWorkingDir(), Command: h.GetCommand(), TTY: h.GetTty(),
		SetupScript: h.GetSetupScript(), NestedDocker: h.GetNestedDocker(), Egress: h.GetEgress(), Sudo: h.GetSudo(),
		SecretEnv: h.GetSecretEnv(), CPULimit: h.GetCpuLimit(), MemoryLimitBytes: h.GetMemoryLimitBytes(),
		PidsLimit: h.GetPidsLimit(), User: h.GetUser(), CreationKey: run, Fingerprint: h.GetFingerprint(),
	}
	return spec, spec.Validate()
}
