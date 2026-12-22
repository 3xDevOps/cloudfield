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

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest/home"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/workerlifecycle"
	"github.com/3xDevOps/cloudfield/internal/workerplacement"
)

// sessionStreams is what the sessions on workers ask of the controller's
// end of their streams: *workerStreams.
type sessionStreams interface {
	Serve(ctx context.Context, run string, generation int64, spec string, files *home.Config, ports map[uint32]string) error
	Routed(ctx context.Context, run domain.RunID, worker string, generation int64) error
	HandedOver(ctx context.Context, run domain.RunID, from int64, worker string, to int64) error
	Ended(ctx context.Context, run domain.RunID, generation int64) error
	Released(ctx context.Context, run domain.RunID, generation int64) error
	Stream(ctx context.Context, conn *sshd.HostConn, nc ssh.NewChannel)
	DialGuest(ctx context.Context, run string, port uint32) (net.Conn, error)
}

// workerHosts is the sessions on workers as the server's VM runtime
// reaches them. It holds what this server gives each of them itself: the
// checkout its create names and the streams its VM opens here.
type workerHosts struct {
	workerlifecycle.Hosts
	s *workerSessions
}

var (
	_ vm.SessionStager = workerHosts{}
	_ vm.BuildChecker  = workerHosts{}
)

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
	if b == nil || worker == "" || !slices.Contains(b.Eligible, worker) {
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

// selected is nil unless a worker is already selected for generation of
// run and a create may not be staged on it now. A create that was sent
// before is sent again without a stage: it does not leave for a worker
// that is no longer shown to run this server's build. A boot is checked
// in routed, on the worker the session's record names.
func (s *workerSessions) selected(ctx context.Context, run string, generation int64) error {
	r, ok, err := s.placer.Reservation(run, generation)
	switch {
	case err != nil:
		return err
	case !ok || r.Worker == "":
		return nil
	}
	return s.eligible(ctx, r.Worker)
}

// eligible is nil only while a create may be staged on worker now: the
// one build stands and worker is shown to run it.
func (s *workerSessions) eligible(ctx context.Context, worker string) error {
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
// was stored with.
func (h workerHosts) Call(ctx context.Context, host domain.HostID, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	if req.GetOp() != "create" {
		return h.Hosts.Call(ctx, host, req)
	}
	checkouts := req.GetSpec().GetCheckouts()
	if len(checkouts) != 1 {
		return nil, fmt.Errorf("server: the create of session %s names %d checkouts, and a session on workers has one", req.GetRunId(), len(checkouts))
	}
	if err := h.s.packs.name(req.GetRunId(), req.GetGeneration(), checkouts[0]); err != nil {
		return nil, err
	}
	if err := h.s.selected(ctx, req.GetRunId(), req.GetGeneration()); err != nil {
		return nil, err
	}
	endBy, reserved, err := h.s.reservedEndBy(req.GetRunId(), req.GetGeneration())
	if err != nil {
		return nil, err
	}
	hosts := h.Hosts
	if reserved {
		hosts.EndBy = func(time.Time) time.Time { return endBy }
	}
	return hosts.Call(ctx, host, req)
}

// reservedEndBy is the latest the sandbox of generation of run may exist,
// as its reservation stored it when the create was first asked, and false
// while nothing is reserved. A create asked again is asked with that very
// time: one counted from the later clock would be another create.
func (s *workerSessions) reservedEndBy(run string, generation int64) (time.Time, bool, error) {
	r, ok, err := s.placer.Reservation(run, generation)
	if err != nil || !ok {
		return time.Time{}, false, err
	}
	return r.Request.EndBy.Time, true, nil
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
	return h.s.packs.stage(run, generation, r.BaseCommit, r.Branch, r.BaseBranch, func(w io.Writer) error {
		return h.s.basePack(ctx, r.WorkspaceID, r.BaseCommit, w)
	})
}

// StateTarget is where a worker mounts a sandbox's state disk, from this
// server's own configuration.
func (h workerHosts) StateTarget() string { return h.s.state.Target }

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
// configured this server makes no new sandbox itself. Every other
// session's row is left as it is.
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
	if err = takes(run); err != nil {
		return "", err
	}
	if err = s.db.AssignRunToWorkers(ctx, run.ID, time.Now()); err != nil {
		return "", fmt.Errorf("server: give session %s to the workers: %w", run.ID, err)
	}
	return store.WorkersNone, nil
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
	if err := s.streams.Routed(ctx, run, worker, generation); err != nil {
		return err
	}
	return s.packs.drop(string(run), generation)
}

// released is workerlifecycle.Config.Released: with the route goes what
// was kept for the creates of run up to the released generation.
func (s *workerSessions) released(ctx context.Context, run domain.RunID, generation int64) error {
	if err := s.streams.Released(ctx, run, generation); err != nil {
		return err
	}
	return s.packs.forget(string(run), generation)
}

// handed answers no handover: nothing this controller holds shows that a
// replacement's sandbox is given the home and the sockets its source
// had, so no route moves to one.
func (s *workerSessions) handed(_ context.Context, run domain.RunID, from int64) (workerHandover, error) {
	return workerHandover{}, fmt.Errorf("server: this controller moves no route of session %s from generation %d to a replacement", run, from)
}

// handedOver is workerlifecycle.Config.HandedOver: the destination is the
// worker this controller's stored create of the generation to is made on.
func (s *workerSessions) handedOver(ctx context.Context, run domain.RunID, from, to int64) error {
	r, err := s.made(string(run), to)
	if err != nil {
		return err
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
	return s.streams.DialGuest(ctx, string(run), port)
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
		},
		s: s,
	}
}
