package workerlifecycle

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Hosts is the sessions on workers as a server's VM runtime reaches the
// machines that run VMs for it (vm.Hosts). A session with no placement on
// workers is not its: Machine answers no machine for it.
//
// A sandbox on a worker is made, started, paused, resumed and stopped
// through it and never removed: it leaves its worker by a Release alone,
// which a destroy may request under the end policy below.
// A create is the session's first, with its checkout made anew, only
// while no worker ever made a sandbox of it; every later one is a return
// from the release the session's record keeps, or is refused.
type Hosts struct {
	Life *Lifecycle
	// Class is the class of every sandbox made, and EndBy the latest it
	// may still exist on its worker, from when its create is first asked.
	Class string
	EndBy func(now time.Time) time.Time
	// Dial opens a stream to port of the sandbox of generation of run on
	// worker, on a link admitted for the Lifecycle's scope now.
	Dial func(ctx context.Context, worker string, run domain.RunID, generation int64, port uint32) (net.Conn, error)
	// Ends permits Lifecycle.End on joined machines. TerminalEnds permits
	// only a verified return of an ended session from its recorded worker.
	Ends         bool
	TerminalEnds bool
}

var _ vm.Hosts = Hosts{}

// noWorker is the machine of a session on workers that no worker holds
// yet. No worker and no joined machine has that name.
const noWorker = domain.HostID(store.WorkersNone)

// Machine is the worker that holds run's sandbox and its generation; for
// a session on workers that no worker holds, noWorker and the generation
// its create will be of. A session that is not on workers has no machine
// here.
func (h Hosts) Machine(ctx context.Context, run string) (domain.HostID, int64, error) {
	p, err := h.Life.cfg.Records.WorkerPlacement(ctx, domain.RunID(run))
	if errors.Is(err, store.ErrNotFound) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	host, generation := machineOf(p)
	return host, generation, nil
}

// machineOf is the machine of a session at p and the generation its
// sandbox is, or will next be made, of.
func machineOf(p store.WorkerPlacement) (domain.HostID, int64) {
	switch p.State {
	case store.WorkerUnplaced:
		return noWorker, p.Generation + 1
	case store.WorkerPlacing:
		return noWorker, p.Generation
	}
	return domain.HostID(p.Worker), p.Generation
}

// Runs is every session a worker may hold a sandbox of.
func (h Hosts) Runs(ctx context.Context) ([]vm.HostRun, error) {
	held, err := h.Life.cfg.Records.WorkerPlacements(ctx)
	if err != nil {
		return nil, err
	}
	runs := make([]vm.HostRun, 0, len(held))
	for run, p := range held {
		host, generation := machineOf(p)
		runs = append(runs, vm.HostRun{Run: string(run), Host: host, Generation: generation})
	}
	return runs, nil
}

// Call carries out req through the Lifecycle. The machine is the one the
// session's record names. A terminal end must also name it. A worker's
// own refusal is answered as refused. A call whose outcome is not known
// is an error, and a retry asks the same worker the same thing.
func (h Hosts) Call(ctx context.Context, host domain.HostID, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	run := domain.RunID(req.GetRunId())
	var err error
	switch req.GetOp() {
	// The worker admits a create itself, under the statement.
	case "admit":
	case "create":
		// A call with no generation would skip the comparison.
		if req.GetGeneration() < 1 {
			err = fmt.Errorf("%w: a create names its generation", ErrState)
			break
		}
		_, err = h.Life.Make(ctx, run, req.GetGeneration(), req.GetSpec(), h.Class, h.EndBy(h.Life.cfg.Now()))
	case "boot":
		err = h.boot(ctx, run)
	case "pause":
		_, err = h.Life.Pause(ctx, run)
	case "resume":
		err = h.Life.Resume(ctx, run)
	case "stop":
		_, err = h.Life.Stop(ctx, run)
	default:
		if req.GetOp() == "destroy" && h.Ends {
			err = h.Life.End(ctx, run)
			break
		}
		if req.GetOp() == "destroy" && h.TerminalEnds {
			err = h.Life.endTerminal(ctx, run, string(host), req.GetGeneration(), false)
			break
		}
		err = fmt.Errorf("%w: a sandbox on a worker takes no %q from its controller: it leaves by a release", ErrRefused, req.GetOp())
	}
	reply := &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusDone}
	switch {
	case errors.Is(err, ErrRefused):
		reply.Status, reply.Error = hostcall.StatusRefused, err.Error()
	case err != nil:
		return nil, err
	}
	return reply, nil
}

// boot is the first boot of a sandbox that never started, and a boot of
// one that did.
func (h Hosts) boot(ctx context.Context, run domain.RunID) error {
	p, err := h.Life.cfg.Records.WorkerPlacement(ctx, run)
	if err != nil {
		return err
	}
	started, err := h.Life.started(run, p)
	if err != nil {
		return err
	}
	if started {
		return h.Life.Boot(ctx, run)
	}
	return h.Life.FirstBoot(ctx, run)
}

// List is what the worker named host lists for the team now, and nothing
// for a session no worker holds.
func (h Hosts) List(ctx context.Context, host domain.HostID) (*hostpb.ListReply, error) {
	if host == noWorker {
		return &hostpb.ListReply{}, nil
	}
	w, err := h.Life.reach(ctx, string(host))
	if err != nil {
		return nil, err
	}
	return w.List(ctx)
}

// DialGuest opens a stream to port of the sandbox at names, while the
// session's record still names it. Dial is given that sandbox, not the
// record's, so a record that changes meanwhile leads to no other.
func (h Hosts) DialGuest(ctx context.Context, at vm.HostRun, port uint32) (net.Conn, error) {
	run := domain.RunID(at.Run)
	p, err := h.Life.cfg.Records.WorkerPlacement(ctx, run)
	if err != nil {
		return nil, err
	}
	if p.Worker == "" || p.Worker != string(at.Host) || p.Generation != at.Generation {
		return nil, fmt.Errorf("%w: worker %q does not hold the sandbox of session %s at generation %d", ErrState, at.Host, run, at.Generation)
	}
	return h.Dial(ctx, string(at.Host), run, at.Generation, port)
}
