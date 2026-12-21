package fleetsession

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"math"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/vmkind"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// kindSession is the kind a create statement gives a session's VM.
const kindSession = string(vmkind.Session)

// Create makes the VM of a session for the controller of ctx's link, under
// the create statement that controller signed for it and the serve order
// this machine holds for its team. It is taken only where Parts lets
// statements create.
//
// The statement names the session, its generation and the shape of its VM:
// req asks for exactly those, and for a VM this machine takes, or nothing
// is checked, held or made. A session this machine has a VM for, of any
// generation and whoever made it, gets no other. The worker's checks then
// record the create, and the machine admits and makes the VM as it does
// any, in the room every team shares, to end when the checks' record says.
//
// A repeat of a create is answered from the records, and nothing is held
// or made for it: not where the machine never answered the create, which
// then stays refused, as does one the machine refused. Its controller
// states another.
func (r *Residents) Create(ctx context.Context, statement string, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	return r.create(ctx, statement, req, nil)
}

// create is Create. Where first is not nil it is set to the admission the
// checks returned for this create, and only by the call that first used the
// statement and whose VM the machine then made: a repeat, a refusal and a
// create the machine did not finish leave it as it was.
func (r *Residents) create(ctx context.Context, statement string, req *hostpb.CallRequest, first *workercheck.Admission) (*hostpb.CallReply, error) {
	l, err := r.sessions.link(ctx)
	if err != nil {
		return nil, refused(err)
	}
	reply := &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused}
	key, err := base64.RawURLEncoding.DecodeString(l.Controller)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, refused(err)
	}
	s, err := placementv1.OpenStatement(statement, key)
	if err != nil {
		reply.Error = "the create statement is not one this link's controller made"
		return reply, nil
	}
	run, generation, spec := req.GetRunId(), req.GetGeneration(), req.GetSpec()
	cpu := spec.GetCpuLimit() * 1000
	shape := workercheck.Shape{CPUMillis: int64(math.Round(cpu)), MemoryBytes: spec.GetMemoryLimitBytes()}
	switch {
	case req.GetOp() != "create" || req.GetOpId() == "" || req.GetSeq() < 2:
		reply.Error = "a create names itself and its ID and is its generation's second call or a later one: the machine's own admission is the one before"
		return reply, nil
	case s.Team != l.Team.String() || s.Session != run || s.Generation != generation || s.Kind != kindSession:
		reply.Error = "the create statement is for something else"
		return reply, nil
	case !(cpu > 0) || math.Abs(cpu-float64(shape.CPUMillis)) > 1e-6 || shape != s.Shape:
		reply.Error = "the VM asked for is not of the create statement's shape"
		return reply, nil
	case r.teams.Takes(run, generation, spec) != nil:
		reply.Error = "this machine does not take the VM asked for"
		return reply, nil
	}

	defer r.creating.lock(l.Team.String() + "/" + run)()
	made, err := r.teams.Made(ctx, run)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "this machine cannot take the create")
	}
	stands := func() bool {
		record, vmErr := r.sessions.worker.VM(l, run)
		return vmErr == nil && record.Generation == generation && record.Grant == s.CreateID
	}
	// may is why the create may not begin now: it is asked before the
	// checks record the create and again just before the VM is made.
	may := func() error {
		now := time.Now()
		switch {
		case !s.EndBy.After(now) || now.After(s.CreateBy.Add(signed.ClockTolerance)):
			return errors.New("the create statement's time has passed")
		case !slices.ContainsFunc(r.sessions.worker.DialTargets(), func(t workercheck.DialTarget) bool {
			return t.Team == l.Team && !t.Withdrawn && t.Epoch == l.Epoch && t.Seq == s.Seq
		}):
			return errors.New("the team's serve order is not the one the create was stated under")
		}
		return r.sessions.MayStart(l.Team)
	}
	again := stands()
	switch {
	case made != 0 && (!again || made != generation):
		reply.Error = "the session already has a VM on this machine"
		return reply, nil
	case !again && may() != nil:
		reply.Error = "this machine starts no VM under the create statement now"
		return reply, nil
	}
	created, err := r.sessions.worker.CreateUnderOrder(l, statement, workercheck.Request{
		Session: run, Kind: s.Kind, Class: s.Class, Shape: shape, EndsAt: s.EndBy.Time,
	}, time.Now())
	switch {
	case err != nil:
		reply.Error = "this machine's checks refused the create"
		if errors.Is(err, workercheck.ErrOverLimits) {
			reply.RefusedClass = string(hostcall.ClassTeam)
		}
		return reply, nil
	case created.Repeat != again || !stands():
		reply.Error = "the create statement was used for a create that no longer stands"
		return reply, nil
	}

	controller := l.Controller
	admitID := callID("admit", controller, run, generation, s.CreateID)
	id := callID("create", controller, run, generation, s.CreateID)
	if again {
		// Asked with no operation, the machine reads its answer to a call
		// and begins nothing: to the create, or to its admission where
		// that was not given and the create so never began.
		for _, recorded := range []string{id, admitID} {
			answer, lookErr := r.teams.Call(ctx, &hostpb.CallRequest{OpId: recorded, RunId: run, Generation: generation})
			if lookErr != nil {
				return nil, status.Error(codes.Unavailable, "this machine cannot take the create")
			}
			if answer.GetRepeat() && (recorded == id || answer.GetStatus() != hostcall.StatusDone) {
				return relayed(reply, answer, recorded), nil
			}
		}
		reply.Error = "this machine did not finish the create, and does not begin it again: state another"
		return reply, nil
	}
	// The VM ends when the checks say, not when anything asked says.
	kept, err := r.sessions.worker.VM(l, run)
	if err != nil || kept.Generation != generation || kept.Grant != s.CreateID || kept.EndsAt.IsZero() {
		reply.Error = "the create statement was used for a create that no longer stands"
		return reply, nil
	}
	admit, err := r.teams.Call(ctx, &hostpb.CallRequest{
		OpId: admitID, RunId: run, Generation: generation, Seq: req.GetSeq() - 1, Op: "admit",
	})
	if err != nil {
		return nil, status.Error(codes.Unavailable, "this machine cannot take the create")
	}
	if admit.GetStatus() != hostcall.StatusDone {
		return relayed(reply, admit, ""), nil
	}
	create, err := r.teams.Call(hostvm.Stated(hostvm.Guarded(vm.EndingAt(ctx, kept.EndsAt), func() error {
		if !stands() {
			return errors.New("the checks no longer record the create")
		}
		return may()
	}), s.CreateID), &hostpb.CallRequest{
		OpId: id, RunId: run, Generation: generation, Seq: req.GetSeq(), Op: "create", Spec: spec, Reservation: admit.GetReservation(),
	})
	if err != nil {
		return nil, status.Error(codes.Unavailable, "this machine cannot take the create")
	}
	if first != nil && create.GetStatus() == hostcall.StatusDone && !create.GetRepeat() {
		*first = created.Admission
	}
	return relayed(reply, create, id), nil
}

// sessionLocks holds one lock for each session a create is being taken
// for, so that two creates of one session are checked and made in turn
// and one team's create waits for no other's.
type sessionLocks struct {
	mu   sync.Mutex
	held map[string]*sessionLock
}

type sessionLock struct {
	mu      sync.Mutex
	waiting int
}

// lock takes key's lock and returns what gives it up.
func (s *sessionLocks) lock(key string) (unlock func()) {
	s.mu.Lock()
	if s.held == nil {
		s.held = map[string]*sessionLock{}
	}
	l := s.held[key]
	if l == nil {
		l = &sessionLock{}
		s.held[key] = l
	}
	l.waiting++
	s.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		s.mu.Lock()
		defer s.mu.Unlock()
		if l.waiting--; l.waiting == 0 {
			delete(s.held, key)
		}
	}
}
