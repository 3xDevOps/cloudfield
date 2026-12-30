package fleetsession

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// endAttemptsEvery is how often a machine looks for attempts whose end has
// come.
const endAttemptsEvery = 15 * time.Second

// errAttemptStays stands for the machine's own reason, which may name its
// paths: the VM is not known to be gone, and the controller asks again.
var errAttemptStays = status.Error(codes.Unavailable, "this machine did not remove the attempt's VM, which it still accounts for")

// removeAttempt removes the VM of the attempt req names for the controller
// of l, and is answered as done only once the VM, its streams and the
// checks' record of it are gone. It waits the turn that attempt's create
// and first boot take.
//
// Only the VM the checks record as an attempt of l's team and controller at
// req's generation is removed. Where they record nothing under that name
// and the machine holds no VM of it, the name is first spent, so that a
// create still on its way makes none (workercheck.Worker.SpendAttempt). A
// VM with no record is an error and is kept.
func (r *Residents) removeAttempt(ctx context.Context, l *workercheck.Link, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	reply := &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused}
	name := req.GetRunId()
	kind := vmkind.WorkerAttempt(name)
	if req.GetOpId() == "" || req.GetGeneration() < 1 || kind == vmkind.Assistant && req.GetGeneration() != 1 {
		reply.Error = "a removal names its call and the generation it removes"
		return reply, nil
	}
	leave, err := r.turn(ctx, l.Team.String()+"/"+name)
	if err != nil {
		return nil, status.FromContextError(err).Err()
	}
	defer leave()
	done, err := r.during(l.Team)
	if err != nil {
		return nil, err
	}
	defer done()
	record, err := r.sessions.worker.VM(l, name)
	switch {
	case errors.Is(err, workercheck.ErrNoSuchSession):
		var made int64
		if made, err = r.teams.Made(ctx, name); err != nil || made != 0 {
			slog.Warn("fleet sessions: an attempt with no record is not removed", "team", l.Team, "attempt", name, "made", made, "error", err)
			return nil, errAttemptStays
		}
		err = r.sessions.worker.SpendAttempt(l, name, r.now())
		if errors.Is(err, workercheck.ErrNoSuchSession) {
			reply.Error = "no such session"
			return reply, nil
		}
		if err == nil {
			err = r.forgetAttempt(l.Team, name, req.GetGeneration())
		}
	case err != nil:
		return nil, refused(err)
	case record.Kind != string(kind) || record.Generation != req.GetGeneration() || kind == vmkind.Assistant && record.Admission.Epoch != l.Epoch:
		reply.Error = "that is no attempt of that generation on this machine"
		return reply, nil
	default:
		err = r.endAttempt(ctx, record)
	}
	if err != nil {
		slog.Warn("fleet sessions: an attempt is not removed", "team", l.Team, "attempt", name, "error", err)
		return nil, errAttemptStays
	}
	reply.Status = hostcall.StatusDone
	return reply, nil
}

// endAttempt removes the VM of the attempt the checks hold as record, has
// the accounts give up its floor and then ends the record, so what fails
// is found and tried again by its record. The attempt's turn is held.
func (r *Residents) endAttempt(ctx context.Context, record workercheck.VMRecord) error {
	team := teamkey.Key(record.Team)
	if err := r.teams.RemoveAttempt(ctx, team, record.Session, record.Generation); err != nil {
		return err
	}
	if err := r.forgetAttempt(team, record.Session, record.Generation); err != nil {
		return err
	}
	if err := r.sessions.worker.EndAttempt(record); err != nil {
		return err
	}
	return r.forgetAttempt(team, record.Session, record.Generation)
}

// forgetAttempt releases the account's floor and retires the attempt
// once the checks no longer record it.
func (r *Residents) forgetAttempt(team teamkey.Key, name string, generation int64) error {
	a := r.accounted()
	if a == nil {
		return nil
	}
	return r.sessions.forgetHeld(a, workercheck.HeldVM{Team: team, Session: name, Generation: generation})
}

// EndAttempts removes every attempt whose end has come, once at its start
// and then every endAttemptsEvery until ctx ends, and returns when no
// removal is under way. systemd stops such a VM at its end; this removes
// what is left of it. It needs no link, so an attempt goes also while its
// controller is away and its team is held. A removal that fails is tried
// again, and holds up no other.
func (r *Residents) EndAttempts(ctx context.Context) {
	var ending sync.WaitGroup
	defer ending.Wait()
	var busy sync.Map
	tick := time.NewTicker(endAttemptsEvery)
	defer tick.Stop()
	for {
		for _, record := range r.sessions.worker.ExpiredAttempts(r.now()) {
			key := record.Team + "/" + record.Session
			if _, under := busy.LoadOrStore(key, true); under {
				continue
			}
			ending.Go(func() {
				defer busy.Delete(key)
				if err := r.endExpired(context.WithoutCancel(ctx), key, record); err != nil {
					slog.Warn("fleet sessions: an attempt whose end has come is not removed yet", "team", record.Team, "attempt", record.Session, "error", err)
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (r *Residents) endExpired(ctx context.Context, key string, record workercheck.VMRecord) error {
	leave, err := r.turn(ctx, key)
	if err != nil {
		return err
	}
	defer leave()
	// Its controller may have removed it before the turn came.
	if !slices.ContainsFunc(r.sessions.worker.ExpiredAttempts(r.now()), func(v workercheck.VMRecord) bool {
		return v.Team == record.Team && v.Session == record.Session && v.Grant == record.Grant
	}) {
		return nil
	}
	// A team that is held stays held: the removal needs nothing of a
	// guest, and lifts no freeze.
	if done, heldErr := r.during(teamkey.Key(record.Team)); heldErr == nil {
		defer done()
	}
	return r.endAttempt(ctx, record)
}
