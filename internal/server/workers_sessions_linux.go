//go:build linux

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workerlifecycle"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
)

// sessionStreams is what the sessions on workers ask of the controller's
// end of their streams: *workerStreams.
type sessionStreams interface {
	Serve(ctx context.Context, run string, generation int64, spec string, files *home.Config, ports map[uint32]string) error
	Routed(ctx context.Context, run domain.RunID, worker string, generation int64) error
	Hold(ctx context.Context, run domain.RunID, from int64, worker string, to int64, spec string) error
	Unhold(ctx context.Context, run domain.RunID, to int64) error
	HandedOver(ctx context.Context, run domain.RunID, from int64, worker string, to int64) error
	Ended(ctx context.Context, run domain.RunID, generation int64) error
	Released(ctx context.Context, run domain.RunID, generation int64) error
	Stream(ctx context.Context, conn *sshd.HostConn, nc ssh.NewChannel)
	DialGuest(ctx context.Context, run string, generation int64, port uint32) (net.Conn, error)
}

// workerHosts is the sessions on workers as the server's VM runtime
// reaches them. It holds what this server gives each of them itself: the
// checkout its create names and the streams its VM opens here.
type workerHosts struct {
	workerlifecycle.Hosts
	s *workerSessions
}

var (
	_ vm.SessionStager     = workerHosts{}
	_ vm.BuildChecker      = workerHosts{}
	_ vm.MovedHosts        = workerHosts{}
	_ vm.SignInHosts       = workerHosts{}
	_ vm.EnvironmentStager = workerHosts{}
)

// OnMoved keeps what the VM runtime gave to be told of a handover: the
// runtime knows each sandbox by the worker and generation it last
// learned.
func (h workerHosts) OnMoved(moved func(run string, host domain.HostID, generation int64)) {
	h.s.moved.Store(&moved)
}

// OnSignIns keeps what the VM runtime gave to be told of sign-ins.
func (h workerHosts) OnSignIns(reach func(name string, host domain.HostID, generation int64) runtime.ID, forget func(name string)) {
	h.s.signInRoutes.Store(&signInRoutes{reach: reach, forget: forget})
}

// DialGuest opens a stream to port of the sandbox at names, or of the VM
// of a sign-in, which has no record but its one create: at must name that
// create's generation and the worker it is made on.
func (h workerHosts) DialGuest(ctx context.Context, at vm.HostRun, port uint32) (net.Conn, error) {
	if kind, _ := vmkind.WorkerSandbox(at.Run); kind == vmkind.Assistant {
		if !h.s.WorkerAssistantsEnabled() || at.Generation != 1 {
			return nil, errNoWorkerSession
		}
		return h.s.dial(ctx, string(at.Host), domain.RunID(at.Run), at.Generation, port)
	}
	if !vmkind.IsSignIn(at.Run) {
		return h.Hosts.DialGuest(ctx, at, port)
	}
	if at.Generation != signInGeneration {
		return nil, fmt.Errorf("server: sign-in %s has no VM of generation %d", at.Run, at.Generation)
	}
	return h.s.dial(ctx, string(at.Host), domain.RunID(at.Run), signInGeneration, port)
}

// SameBuild is nil only while the recorded artifact, the binary this
// server was started from and the build the fleet's settings name are one
// and the same, and every worker a create may be staged on is shown to
// run it with this server's own state mapping. Each is read again at
// every call but the server's own binary, which cannot change while it
// runs.
func (h workerHosts) SameBuild(ctx context.Context) error {
	if err := h.s.oneBuild(ctx); err != nil {
		return err
	}
	if h.s.build.Current != nil {
		// Workers come and go: one that cannot be shown to run the build
		// keeps no session off another, and is refused as itself in shown.
		return nil
	}
	for _, worker := range h.s.build.Eligible {
		if err := h.s.shown(ctx, worker); err != nil {
			return err
		}
	}
	return nil
}

// oneBuild is nil only while there is build evidence and its artifact,
// this server's binary and the fleet's named build are one SHA-256.
func (s *workerSessions) oneBuild(ctx context.Context) error {
	b := s.build
	if b == nil {
		return errors.New("server: nothing shows which build the workers run")
	}
	fleet, err := b.Fleet(ctx)
	if err != nil {
		return fmt.Errorf("server: read the build the fleet's settings name: %w", err)
	}
	sum, err := hex.DecodeString(b.Artifact)
	switch {
	case err != nil || len(sum) != sha256.Size:
		return errors.New("server: the recorded artifact is no SHA-256")
	case !strings.EqualFold(s.running, b.Artifact):
		return fmt.Errorf("server: this server runs the binary with SHA-256 %s, not the recorded artifact %s", s.running, b.Artifact)
	case !strings.EqualFold(fleet, b.Artifact):
		return fmt.Errorf("server: the fleet's settings name the build %q, not the recorded artifact %s", fleet, b.Artifact)
	}
	return nil
}

// shown is nil only while worker is one of the workers a create may be
// staged on and is shown to run the recorded artifact, keeping a state
// disk as this server's own configuration has it.
func (s *workerSessions) shown(ctx context.Context, worker string) error {
	b := s.build
	if b == nil || worker == "" || !slices.Contains(b.workers(), worker) {
		return fmt.Errorf("server: worker %q is not one a create may be staged on", worker)
	}
	e, err := b.Worker(ctx, worker)
	switch {
	case err != nil:
		return fmt.Errorf("server: nothing shows what worker %s runs: %w", worker, err)
	case !strings.EqualFold(e.Build, b.Artifact):
		return fmt.Errorf("server: worker %s is shown to run the build %q, not the recorded artifact %s", worker, e.Build, b.Artifact)
	case e.StateDir != s.state.Dir || e.StateTarget != s.state.Target:
		return fmt.Errorf("server: worker %s keeps a state disk of %q at %q, not of %q at %q as this server does", worker, e.StateDir, e.StateTarget, s.state.Dir, s.state.Target)
	}
	return nil
}

// eligible is nil only while a create may be staged on worker now: the
// one build stands and worker is shown to run it.
func (s *workerSessions) eligible(ctx context.Context, worker string) error {
	if s.removing.of(worker) {
		return fmt.Errorf("server: machine %s is being removed", worker)
	}
	if err := s.oneBuild(ctx); err != nil {
		return err
	}
	return s.shown(ctx, worker)
}

// Call keeps the checkout a create's spec names, with the record of its
// pack, before the lifecycle takes the create: its stage sends that
// checkout. A session on workers has exactly one. A create whose worker
// is already selected is passed on only while that worker is eligible,
// and a create that is reserved already keeps the end its reservation
// was stored with. A boot is checked in routed, on the worker the
// session's record names.
func (h workerHosts) Call(ctx context.Context, host domain.HostID, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	if req.GetOp() == "destroy" && h.s.joined {
		// The VM of a session that left a removed machine is that machine's
		// to discard, and nothing is asked of it. Only the recorded move of
		// that very sandbox says so.
		t, err := h.s.db.RunTransfer(ctx, domain.RunID(req.GetRunId()))
		if err == nil && t.Generation == req.GetGeneration() {
			return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusDone}, nil
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	if req.GetOp() != "create" {
		return h.Hosts.Call(ctx, host, req)
	}
	checkouts := req.GetSpec().GetCheckouts()
	if len(checkouts) != 1 {
		return nil, fmt.Errorf("server: the create of session %s names %d checkouts, and a session on workers has one", req.GetRunId(), len(checkouts))
	}
	// One read of what is reserved answers both: the worker a create that
	// was sent before would leave for again without a stage, and the end
	// that create was first asked with. A create asked again is asked
	// with that very end, since one counted from the later clock would be
	// another create.
	r, reserved, err := h.s.placer.Reservation(req.GetRunId(), req.GetGeneration())
	// A generation an earlier epoch reserved is the lifecycle's to answer,
	// and no checkout is named for it here: whether one is named says
	// whether that earlier create could have been staged for.
	if errors.Is(err, workerplacement.ErrSuperseded) {
		return h.Hosts.Call(ctx, host, req)
	}
	if err != nil {
		return nil, err
	}
	hosts := h.Hosts
	if reserved {
		if r.Worker != "" {
			if err = h.s.eligible(ctx, r.Worker); err != nil {
				return nil, err
			}
		}
		sum, sumErr := workerplacement.SpecSum(req.GetSpec())
		if sumErr != nil {
			return nil, sumErr
		}
		if r.Request.Version != placementv1.Version {
			return nil, workerplacement.ErrReserved
		}
		endBy := r.Request.EndBy.Time
		hosts.EndBy = func(time.Time) time.Time { return endBy }
		if r.Spec != sum {
			// The lifecycle settles the original create or gives it up.
			// Keep its checkout for any discard.
			return hosts.Call(ctx, host, req)
		}
	}
	if err = h.s.packs.name(req.GetRunId(), req.GetGeneration(), checkouts[0]); err != nil {
		return nil, err
	}
	return hosts.Call(ctx, host, req)
}

// Checkout answers the checkout of run's create at generation from the
// session's own row, with the pack of its base commit kept on this
// server until that create is made or what was staged for it discarded.
func (h workerHosts) Checkout(ctx context.Context, run string, generation int64) (*hostpb.CheckoutStage, error) {
	r, err := h.s.db.GetRun(ctx, domain.RunID(run))
	if err != nil {
		return nil, err
	}
	if err = takes(r); err != nil {
		return nil, err
	}
	write := func(w io.Writer) (string, error) {
		if packErr := h.s.basePack(ctx, r.WorkspaceID, r.BaseCommit, w); packErr != nil || !h.s.joined {
			return "", packErr
		}
		// The workspace can change after launch. A PR may also have a
		// different destination from its workspace.
		engine := h.s.git()
		if engine == nil {
			return "", errors.New("the git engine is not started")
		}
		checkout, ok, checkoutErr := engine.VMCheckout(r.ID, 0, 0)
		if checkoutErr != nil {
			return "", checkoutErr
		}
		if !ok || !domain.MachineOriginAllowed(checkout.Origin) {
			return "", fmt.Errorf("server: session %s has no checkout that can run on a joined machine", r.ID)
		}
		return checkout.Origin, nil
	}
	reservation, reserved, err := h.s.placer.Reservation(run, generation)
	if errors.Is(err, workerplacement.ErrSuperseded) {
		// A new pack would look like proof that no earlier create named it.
		write = nil
	} else if err != nil {
		return nil, err
	} else if reserved {
		if reservation.Request.Version != placementv1.Version {
			return nil, workerplacement.ErrReserved
		}
		write = nil
	}
	checkout, err := h.s.packs.stage(run, generation, r.BaseCommit, r.Branch, r.BaseBranch, write)
	if reserved && errors.Is(err, workerplacement.ErrSuperseded) {
		return nil, fmt.Errorf("server: no checkout kept for generation %d of session %s: %w", generation, run, workerplacement.ErrReserved)
	}
	return checkout, err
}

// StateTarget is where a worker mounts a sandbox's state disk, from this
// server's own configuration.
func (h workerHosts) StateTarget() string { return h.s.state.Target }

// StateDirs has every agent run on a joined machine: each directory an
// agent keeps on its state disk is one of the disk's.
func (h workerHosts) StateDirs() bool { return h.s.joined }

// EmptyStateDisk keeps the worker's recovery disk away from the home
// when the agent has no database directory of its own.
func (h workerHosts) EmptyStateDisk() bool {
	return !h.s.joined && h.s.launchEnvironment != nil && h.s.state.Dir == hostproto.StateDir && h.s.state.Target == hostproto.StateTarget
}

// Environment names a saved environment to the machines that hold a copy.
func (h workerHosts) Environment(ctx context.Context, run, image string) (string, error) {
	if h.s.environment == nil {
		return "", nil
	}
	return h.s.environment(ctx, run, image)
}

func (h workerHosts) EnvironmentDefaults(ctx context.Context, run, image, digest string) ([]string, string, error) {
	if h.s.launchEnvironment == nil {
		return nil, "", nil
	}
	if h.s.environmentDefaults == nil || digest == "" {
		return nil, "", errWorkerEnvironment
	}
	return h.s.environmentDefaults(ctx, run, image, digest)
}

// Serve serves the home and the sockets files and ports name to the
// sandbox of generation of run. The streams are given the sum of spec,
// the spec that create sent and files and ports were read with, and never
// the spec, which holds the session's environment.
func (h workerHosts) Serve(ctx context.Context, run string, generation int64, spec *hostpb.HostSpec, files *home.Config, ports map[uint32]string) error {
	if spec == nil {
		return fmt.Errorf("server: serve the streams of session %s: no spec was sent", run)
	}
	sum, err := workerplacement.SpecSum(spec)
	if err != nil {
		return fmt.Errorf("server: serve the streams of session %s: %w", run, err)
	}
	if h.s.native != nil && !vmkind.IsSignIn(run) {
		r, err := h.s.db.GetRun(ctx, domain.RunID(run))
		if err != nil {
			return err
		}
		return h.s.routes.serve(ctx, run, generation, sum, files, ports, workerProfile(r.Harness, spec, files, h.s.state.Target))
	}
	return h.s.streams.Serve(ctx, run, generation, sum, files, ports)
}

// takes is nil for a session a worker can make the sandbox of: one
// repository, on a branch of its own made from a recorded base.
func takes(r *domain.Run) error {
	switch {
	case r.Spare:
		return fmt.Errorf("server: session %s is a spare, which no worker takes", r.ID)
	case len(r.Extras) > 0:
		return fmt.Errorf("server: session %s has more than one repository, which no worker takes yet", r.ID)
	case r.BaseCommit == "" || r.BaseBranch == "" || r.Branch == "" || r.Branch == r.BaseBranch:
		return fmt.Errorf("server: session %s has no branch of its own from a recorded base, which a worker's checkout needs", r.ID)
	}
	return nil
}

// Session is scheduler.WorkerSessions. A session that is on workers
// answers the worker that holds its sandbox, or store.WorkersNone while
// none does. One that never had a sandbox and is on no machine becomes a
// session on workers here, or is refused: with sessions on workers
// configured this server makes no new sandbox itself, unless they are its
// joined machines: a session whose launch gave it to none stays here.
// Every other session's row is left as it is.
func (s *workerSessions) Session(ctx context.Context, run *domain.Run) (string, error) {
	p, err := s.db.WorkerPlacement(ctx, run.ID)
	switch {
	case err == nil && p.Worker != "":
		return p.Worker, nil
	case err == nil:
		return store.WorkersNone, nil
	case !errors.Is(err, store.ErrNotFound):
		return "", err
	case run.Spare || run.Machine != "" || run.VMGeneration != 0:
		return "", nil
	}
	if s.joined {
		// A session of this server keeps generation 0 for ever, so only the
		// choice stored at its launch tells a new one from an old one.
		machine, readErr := s.db.PlacedMachine(ctx, run.ID)
		if readErr != nil || machine == "" {
			return "", readErr
		}
	}
	if err = takes(run); err != nil {
		return "", err
	}
	if err = s.db.AssignRunToWorkers(ctx, run.ID, time.Now()); err != nil {
		return "", fmt.Errorf("server: give session %s to the workers: %w", run.ID, err)
	}
	return store.WorkersNone, nil
}

// BackToServer is scheduler.MachineReturns: run, which a launch gave to a
// joined machine that made nothing for it, is this server's own from here.
func (s *workerSessions) BackToServer(ctx context.Context, run domain.RunID) error {
	// Checkout can stage the next generation before the create reserves it.
	_, generation, err := s.hosts().Machine(ctx, string(run))
	if err != nil {
		return err
	}
	if err = s.lifecycle.GiveBack(ctx, run); err != nil {
		return err
	}
	return s.packs.forget(string(run), generation)
}

// Placed is the worker that holds run's sandbox now and that sandbox's
// generation, and no worker for a session on workers that none holds. It
// reads the session's record and changes nothing. A session that is not
// on workers is an error.
func (s *workerSessions) Placed(ctx context.Context, run domain.RunID) (string, int64, error) {
	p, err := s.db.WorkerPlacement(ctx, run)
	switch {
	case err != nil:
		return "", 0, err
	case p.State != store.WorkerPlaced:
		return "", p.Generation, nil
	}
	return p.Worker, p.Generation, nil
}

// routed is workerlifecycle.Config.Routed, which the lifecycle asks under
// the session's hold with the worker its own record names, before a first
// boot and every later one. No stream is served and nothing is removed
// for a worker that is not shown to run this server's build now. A
// session is routed only once its create is made, so the pack that create
// was staged from goes then.
func (s *workerSessions) routed(ctx context.Context, run domain.RunID, worker string, generation int64) error {
	if err := s.eligible(ctx, worker); err != nil {
		return err
	}
	if s.native != nil {
		made, err := s.made(string(run), generation)
		if err != nil {
			return err
		}
		if made.Boot.State != hostcall.StatusDone {
			if err = s.native.ResumeWorkerNative(ctx, run, worker, generation); err != nil {
				return err
			}
		}
	}
	if err := s.streams.Routed(ctx, run, worker, generation); err != nil {
		return err
	}
	return s.packs.drop(string(run), generation)
}

func (s *workerSessions) FinishWorkerEnd(ctx context.Context, run domain.RunID, worker string, generation int64) error {
	if !s.TimedReleaseEnabled() {
		return workerlifecycle.ErrRefused
	}
	return s.lifecycle.FinishTerminalReturn(ctx, run, worker, generation)
}

// released is workerlifecycle.Config.Released: with the route goes what
// was kept for the creates of run up to the released generation.
func (s *workerSessions) released(ctx context.Context, run domain.RunID, generation int64) error {
	if err := s.streams.Released(ctx, run, generation); err != nil {
		return err
	}
	return s.packs.forget(string(run), generation)
}

// handed is the handover this controller's records keep of run from the
// generation from. The streams hand a route over only to a sandbox they
// already hold in its place, which a replacement holds only after it was
// checked against what it replaces.
func (s *workerSessions) handed(ctx context.Context, run domain.RunID, from int64) (workerHandover, error) {
	h, err := s.db.RunHandover(ctx, run, from)
	if err != nil {
		return workerHandover{}, fmt.Errorf("server: the handover of session %s from generation %d: %w", run, from, err)
	}
	return workerHandover{FromWorker: h.FromMachine, ToWorker: h.ToMachine, ToGeneration: h.ToGeneration}, nil
}

// handedOver is workerlifecycle.Config.HandedOver, which the lifecycle
// asks once the session's record names the generation to: the
// destination is the worker this controller's stored create of that
// generation is made on. The VM runtime is told first, whatever becomes
// of the streams: the record has moved, and nothing of the session is to
// be asked of the worker and generation it left.
func (s *workerSessions) handedOver(ctx context.Context, run domain.RunID, from, to int64) error {
	r, err := s.made(string(run), to)
	if err != nil {
		return err
	}
	if moved := s.moved.Load(); moved != nil {
		(*moved)(string(run), domain.HostID(r.Worker), to)
	}
	return s.streams.HandedOver(ctx, run, from, r.Worker, to)
}

// dial is workerlifecycle.Hosts.Dial: a stream into the sandbox of
// generation of run opens on its route alone, while this controller's
// stored create of that generation stands on worker.
func (s *workerSessions) dial(ctx context.Context, worker string, run domain.RunID, generation int64, port uint32) (net.Conn, error) {
	r, err := s.made(string(run), generation)
	switch {
	case err != nil:
		return nil, err
	case r.Worker != worker:
		return nil, fmt.Errorf("server: generation %d of session %s is not made on worker %q", generation, run, worker)
	}
	return s.streams.DialGuest(ctx, string(run), generation, port)
}

// reconcile reads what the workers say of this controller's sessions,
// once a link carries calls, and logs what it found. It changes only what
// workerlifecycle.Reconcile settles.
func (s *workerSessions) reconcile(worker string) {
	ctx, cancel := context.WithTimeout(context.Background(), workerReadTimeout)
	defer cancel()
	findings, err := s.lifecycle.Reconcile(ctx)
	if err != nil {
		slog.Warn("server: the sessions on workers were not read after a link opened", "worker", worker, "error", err)
	}
	for _, f := range findings {
		slog.Info("server: a session on workers is not simply placed", "session", f.Run, "was", f.Was.State, "now", f.Now.State, "note", f.Note)
	}
	if s.joined {
		s.settleRemovals(ctx, worker)
	}
}

func (s *workerSessions) streamsOf(ctx context.Context, conn *sshd.HostConn, nc ssh.NewChannel) {
	s.streams.Stream(ctx, conn, nc)
}

func (s *workerSessions) hosts() vm.Hosts {
	return workerHosts{
		Hosts: workerlifecycle.Hosts{
			Life: s.lifecycle, Class: s.class,
			EndBy: func(now time.Time) time.Time { return now.Add(s.lifetime) },
			Dial:  s.dial,
			Ends:  s.joined, TerminalEnds: s.TimedReleaseEnabled(),
		},
		s: s,
	}
}
