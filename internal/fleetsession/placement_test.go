package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
)

// linked is this machine's create and first boot as a controller reaches
// them on one link.
type linked struct {
	ctx     context.Context
	service *Residents
}

func (l linked) Create(_ context.Context, statement string, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	return l.service.Create(l.ctx, statement, req)
}

func (l linked) FirstBoot(_ context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	return l.service.FirstBoot(l.ctx, req)
}

// placedSpec is the VM a placed create asks for: that of createCall.
func placedSpec() *hostpb.HostSpec { return createCall("", 0).GetSpec() }

// held is the serve order h's machine holds for team now.
func (h *lot) held(team string) (workercheck.DialTarget, bool) {
	targets := h.s.worker.DialTargets()
	i := slices.IndexFunc(targets, func(t workercheck.DialTarget) bool { return t.Team.String() == team && !t.Withdrawn })
	if i < 0 {
		return workercheck.DialTarget{}, false
	}
	return targets[i], true
}

// picking is a selection service with one worker to give, named worker,
// under the order h's machine holds for the team that asks. It reserves
// once for each create ID of a team and keeps every request.
type picking struct {
	h        *lot
	worker   string
	asked    []workerplacement.Request
	reserved map[string]workerplacement.Reply
}

func (p *picking) Select(_ context.Context, r workerplacement.Request) (workerplacement.Reply, error) {
	p.asked = append(p.asked, r)
	key := r.Team + "/" + r.CreateID
	if reply, ok := p.reserved[key]; ok {
		return reply, nil
	}
	order, ok := p.h.held(r.Team)
	if !ok {
		return workerplacement.Reply{}, workerplacement.ErrUnavailable
	}
	reply := workerplacement.Reply{OrderRef: order.Ref, Statement: placementv1.Statement{
		Version: r.Version, Cell: r.Cell, Worker: p.worker, Team: r.Team, Controller: r.Controller, Epoch: r.Epoch,
		Under: placementv1.UnderOrder, Seq: order.Seq, Session: r.Session, Kind: r.Kind, Class: r.Class, Generation: r.Generation,
		Shape: r.Shape, EndBy: r.EndBy, CreateID: r.CreateID, IssuedAt: r.IssuedAt, CreateBy: r.CreateBy,
	}}
	p.reserved[key] = reply
	return reply, nil
}

// placer is the controller of team that holds host as it starts, with its
// reservations in dir. The order this machine holds for the team stands
// where the controller's verified view of its assignments would, and
// every call goes on a new link to this machine.
func (h *lot) placer(team string, host ed25519.PrivateKey, service *picking, dir workerplacement.Dir) *workerplacement.Placer {
	h.t.Helper()
	p, err := workerplacement.New(workerplacement.Config{
		Scope: workerplacement.Scope{Operator: testOperator, Cell: testCell, Team: team, Controller: placementv1.ControllerName(host.Public().(ed25519.PublicKey)), Epoch: 3},
		Key:   host, Selector: service, Reservations: dir,
		Authorized: func(_ context.Context, scope workerplacement.Scope, worker string) (workerplacement.Assignment, error) {
			order, ok := h.held(scope.Team)
			if !ok || worker != service.worker {
				return workerplacement.Assignment{}, errors.New("the team is not assigned that worker")
			}
			return workerplacement.Assignment{Worker: worker, Epoch: order.Epoch, Seq: order.Seq, Ref: order.Ref}, nil
		},
		Limits: func(context.Context, workerplacement.Scope, workerplacement.Request) error { return nil },
		Unused: func(context.Context, workerplacement.Scope, string, int64) error { return nil },
		Called: func(context.Context, workerplacement.Scope, string, int64) (int64, error) { return 0, nil },
		Worker: func(context.Context, workerplacement.Scope, workerplacement.Assignment) (workerplacement.Calls, error) {
			ctx, _ := h.on(team, host)
			return linked{ctx, h.service}, nil
		},
		Now: func() time.Time { return h.clock },
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

// A controller that is given this machine by a selection makes one VM on
// it under its team's order and first starts it once, also when it asks
// again after it and the machine's agent started anew. Two teams do so
// with one session ID and generation, each for its own VM under its own
// create ID.
func TestAPlacedCreateMakesAndStartsOneVMThroughRetries(t *testing.T) {
	h := newLot(t, true)
	dir := workerplacement.Dir(t.TempDir())
	service := &picking{h: h, worker: testWorker, reserved: map[string]workerplacement.Reply{}}
	want := workerplacement.Want{Session: "run-1", Generation: 1, Class: "standard", EndBy: h.now.Add(time.Hour)}
	var did []string
	for _, c := range []struct {
		team string
		host ed25519.PrivateKey
	}{{teamA, firstOfA}, {teamB, onlyOfB}} {
		reply, err := h.placer(c.team, c.host, service, dir).Create(t.Context(), want, placedSpec())
		if err != nil || reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() || reply.GetState().GetBooted() {
			t.Fatalf("team %s's create = %v, %v", c.team, reply, err)
		}
		h.restart()
		p := h.placer(c.team, c.host, service, dir)
		if reply, err = p.Create(t.Context(), want, placedSpec()); err != nil || reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
			t.Fatalf("team %s's create asked again = %v, %v", c.team, reply, err)
		}
		kept, ok, err := dir.Load(workerplacement.Key{Operator: testOperator, Cell: testCell, Team: c.team, Session: "run-1", Generation: 1})
		if err != nil || !ok || kept.Worker != testWorker {
			t.Fatalf("team %s's reservation = %+v, %v, %v", c.team, kept, ok, err)
		}
		_, l := h.on(c.team, c.host)
		record, err := h.s.worker.VM(l, "run-1")
		if err != nil || record.Generation != 1 || record.Grant != kept.Request.CreateID || record.Admission.Under != workercheck.UnderOrder ||
			record.Admission.GrantID != kept.OrderRef || !record.EndsAt.Equal(want.EndBy) {
			t.Fatalf("the checks record team %s's create as %+v, %v", c.team, record, err)
		}
		if reply, err = p.FirstBoot(t.Context(), "run-1", 1); err != nil || reply.GetStatus() != hostcall.StatusDone || !reply.GetState().GetBooted() {
			t.Fatalf("team %s's first boot = %v, %v", c.team, reply, err)
		}
		did = append(did, "create "+c.team+"-run-1", "start "+c.team+"-run-1")
	}
	if got := h.yard.did(); !slices.Equal(got, did) {
		t.Errorf("the engine was asked %v, want %v", got, did)
	}
	if len(service.asked) != 4 || service.asked[0] != service.asked[1] || service.asked[2] != service.asked[3] ||
		service.asked[0].CreateID == service.asked[2].CreateID || len(service.reserved) != 2 {
		t.Errorf("the selection service reserved %d times for %+v", len(service.reserved), service.asked)
	}
}

// A statement for a worker this machine is not, sent to it all the same,
// makes nothing here.
func TestAPlacedCreateForAnotherWorkerMakesNothingHere(t *testing.T) {
	h := newLot(t, true)
	service := &picking{h: h, worker: "worker-2", reserved: map[string]workerplacement.Reply{}}
	want := workerplacement.Want{Session: "run-1", Generation: 1, Class: "standard", EndBy: h.now.Add(time.Hour)}
	reply, err := h.placer(teamA, firstOfA, service, workerplacement.Dir(t.TempDir())).Create(t.Context(), want, placedSpec())
	if err != nil || reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
		t.Fatalf("the create = %v, %v", reply, err)
	}
	if got := h.yard.did(); len(got) != 0 || h.recorded() != 0 {
		t.Errorf("the engine was asked %v, and the checks record generation %d", got, h.recorded())
	}
}

// Once the team's order on this machine is withdrawn, its controller's
// placement first starts nothing here: the VM stays as it was made.
func TestAPlacedCreateIsNotFirstStartedAfterItsOrderIsWithdrawn(t *testing.T) {
	h := newLot(t, true)
	service := &picking{h: h, worker: testWorker, reserved: map[string]workerplacement.Reply{}}
	want := workerplacement.Want{Session: "run-1", Generation: 1, Class: "standard", EndBy: h.now.Add(time.Hour)}
	p := h.placer(teamA, firstOfA, service, workerplacement.Dir(t.TempDir()))
	reply, err := p.Create(t.Context(), want, placedSpec())
	if err != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v, %v", reply, err)
	}
	if err = h.order(h.s, teamA, workercheck.ActionWithdraw, 3, 2); err != nil {
		t.Fatal(err)
	}
	if _, err = p.FirstBoot(t.Context(), "run-1", 1); !errors.Is(err, workerplacement.ErrNotAssigned) {
		t.Fatalf("the first boot under a withdrawn order: %v", err)
	}
	if got := h.yard.did(); !slices.Equal(got, []string{"create " + teamA + "-run-1"}) {
		t.Errorf("the engine was asked %v", got)
	}
}
