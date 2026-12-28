package fleetsession

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// admitting is team A's controller beside h's machine: its view of the
// team's assignments, the links it admits and a placer that creates only
// through them. Its view is installed by the test, as a verified answer of
// the reader named "reader" would be.
type admitting struct {
	h      *lot
	scope  workeradmission.Scope
	reader *workeradmission.Reader
	links  *workeradmission.Links[linked]
	placer *workerplacement.Placer
	// revision is that of the view last installed.
	revision uint64
	// held is set while a change to the view is signalled and not read.
	held bool
}

func newAdmitting(h *lot, service *picking) *admitting {
	h.t.Helper()
	c := &admitting{h: h, scope: workeradmission.Scope{
		Operator: testOperator, Cell: testCell, Team: teamA, ControllerKey: placementv1.ControllerName(firstOfA.Public().(ed25519.PublicKey)), Epoch: 3,
	}}
	var err error
	c.reader, err = workeradmission.New(workeradmission.Config{
		Scope: c.scope, Reader: "reader", Store: workeradmission.FileStore{Path: filepath.Join(h.t.TempDir(), "view.json")},
		Rand: rand.Reader, RequestTimeout: time.Minute, Now: func() time.Time { return h.clock }, Denied: func(string) bool { return false },
	})
	if err != nil {
		h.t.Fatal(err)
	}
	c.links, err = workeradmission.NewLinks[linked](workeradmission.LinksConfig{
		Reader:   c.reader,
		Identity: keys(h.identity),
		Controller: func(now time.Time) (workeradmission.Scope, workeradmission.Validity, error) {
			return c.scope, workeradmission.Validity{NotBefore: now.Add(-time.Hour), NotAfter: now.Add(23 * time.Hour)}, nil
		},
		Held: func() bool { return c.held },
		Now:  func() time.Time { return h.clock },
	})
	if err != nil {
		h.t.Fatal(err)
	}
	c.placer, err = workerplacement.New(workerplacement.Admitted(workerplacement.Config{
		Scope: workerplacement.Scope{Operator: c.scope.Operator, Cell: c.scope.Cell, Team: c.scope.Team, Controller: c.scope.ControllerKey, Epoch: 3},
		Key:   firstOfA, Selector: service, Reservations: workerplacement.Dir(h.t.TempDir()),
		Limits: func(context.Context, workerplacement.Scope, workerplacement.Request) error { return nil },
		Unused: func(context.Context, workerplacement.Scope, string, int64) error { return nil },
		Called: func(context.Context, workerplacement.Scope, string, int64) (int64, error) { return 0, nil },
		Now:    func() time.Time { return h.clock },
	}, c.links))
	if err != nil {
		h.t.Fatal(err)
	}
	return c
}

// row is the view's row for h's machine under the order the machine holds
// for team A now.
func (c *admitting) row() workeradmission.Entry {
	c.h.t.Helper()
	targets := c.h.s.worker.DialTargets()
	i := slices.IndexFunc(targets, func(t workercheck.DialTarget) bool { return t.Team.String() == teamA })
	if i < 0 {
		c.h.t.Fatal("the machine holds no order for the team")
	}
	order := targets[i]
	e := workeradmission.Entry{Worker: testWorker, Action: workeradmission.Assign, OrderEpoch: uint64(order.Epoch), OrderSeq: uint64(order.Seq), OrderRef: order.Ref}
	if order.Withdrawn {
		e.Action, e.ResidentOnly = workeradmission.Withdraw, true
	}
	return e
}

// install gives the controller a current view with rows, and has its
// links reviewed against it.
func (c *admitting) install(rows ...workeradmission.Entry) {
	c.h.t.Helper()
	c.revision++
	view := &workeradmission.View{
		Scope: c.scope, Head: workeradmission.Head{Revision: c.revision, Issuance: c.revision, Digest: [32]byte{byte(c.revision)}},
		IssuedAt: c.h.clock.Add(-time.Minute), ExpiresAt: c.h.clock.Add(time.Hour), Complete: true, Workers: rows,
	}
	req, err := c.reader.Begin("channel")
	if err == nil {
		err = c.reader.Apply(workeradmission.Response{
			Channel: req.Channel, Peer: "reader", Nonce: req.Nonce, Scope: c.scope, Kind: workeradmission.Current, Head: view.Head, View: view,
		})
	}
	c.links.Review()
	if err != nil {
		c.h.t.Fatalf("install view %d: %v", c.revision, err)
	}
}

// link opens the machine's link to the controller under row, with a
// machine certificate for the key its connection proved, and carries the
// controller's calls to the machine's service as it is now.
func (c *admitting) link(row workeradmission.Entry) error {
	c.h.t.Helper()
	key := testKey(9).Public().(ed25519.PublicKey)
	ctx, _ := c.h.on(teamA, firstOfA)
	_, err := c.links.Open(workeradmission.Presented{
		PeerKey: key,
		MachineCertificate: checktest.Sign(c.h.identity, signed.MachineCertificate, fleetv1.MachineCertificate{
			Version: fleetv1.Version, Operator: testOperator, CellID: testCell, WorkerID: testWorker,
			PublicKey: placementv1.ControllerName(key), Classes: []string{},
			IssuedAt: signed.At(c.h.clock.Add(-time.Hour)), NotAfter: signed.At(c.h.clock.Add(23 * time.Hour)),
		}),
		OrderAction: row.Action, OrderRef: row.OrderRef, OrderEpoch: row.OrderEpoch, OrderSeq: row.OrderSeq,
	}, linked{ctx, c.h.service}, func() {})
	return err
}

// A controller creates on a worker only while its verified view assigns
// the worker and the worker's admitted link is open: the create and the
// first boot then go out on that link to the machine's own checks, once
// each through a retry. With no view, no link, a view that names another
// order, or a change to the view that is not yet read, nothing is signed
// for the machine.
func TestAnAdmittedWorkerTakesAPlacedCreateAndFirstBoot(t *testing.T) {
	h := newLot(t, true)
	service := &picking{h: h, worker: testWorker, reserved: map[string]workerplacement.Reply{}}
	c := newAdmitting(h, service)
	want := workerplacement.Want{Session: "run-1", Generation: 1, Class: "standard", EndBy: h.now.Add(time.Hour)}

	if _, err := c.placer.Create(t.Context(), want, placedSpec()); !errors.Is(err, workerplacement.ErrNotAssigned) || !errors.Is(err, workeradmission.ErrNoLink) {
		t.Fatalf("Create with no view and no link: %v", err)
	}
	row := c.row()
	stale := row
	stale.OrderSeq, stale.OrderRef = row.OrderSeq+1, workercheck.Reference("another order")
	c.install(stale)
	if err := c.link(stale); err != nil {
		t.Fatal(err)
	}
	if _, err := c.placer.Create(t.Context(), want, placedSpec()); !errors.Is(err, workerplacement.ErrNotAssigned) {
		t.Fatalf("Create under an order the view does not have: %v", err)
	}
	if got := h.yard.did(); len(got) != 0 || h.recorded() != 0 {
		t.Fatalf("the engine was asked %v before the worker was admitted under its order", got)
	}

	c.install(row)
	if err := c.link(row); err != nil {
		t.Fatal(err)
	}
	c.held = true
	if _, err := c.placer.Create(t.Context(), want, placedSpec()); !errors.Is(err, workeradmission.ErrChangePending) {
		t.Fatalf("Create while a change to the view is not yet read: %v", err)
	}
	if got := h.yard.did(); len(got) != 0 || h.recorded() != 0 {
		t.Fatalf("the engine was asked %v while a change to the view was not yet read", got)
	}
	c.held = false
	reply, err := c.placer.Create(t.Context(), want, placedSpec())
	if err != nil || reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
		t.Fatalf("the create = %v, %v", reply, err)
	}
	if reply, err = c.placer.Create(t.Context(), want, placedSpec()); err != nil || reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
		t.Fatalf("the create asked again = %v, %v", reply, err)
	}
	if reply, err = c.placer.FirstBoot(t.Context(), "run-1", 1); err != nil || reply.GetStatus() != hostcall.StatusDone || !reply.GetState().GetBooted() {
		t.Fatalf("the first boot = %v, %v", reply, err)
	}
	if got := h.yard.did(); !slices.Equal(got, []string{"create " + teamA + "-run-1", "start " + teamA + "-run-1"}) {
		t.Errorf("the engine was asked %v", got)
	}
	if len(service.reserved) != 1 || service.asked[0] != service.asked[len(service.asked)-1] {
		t.Errorf("the selection service reserved %d times for %+v", len(service.reserved), service.asked)
	}
}

// A worker kept only for what it already runs first starts nothing new:
// once the view withdraws the worker with cover for its residents, the
// link stays and the placed create's first boot is refused before it is
// sent.
func TestAWorkerKeptForItsResidentsFirstStartsNoPlacedCreate(t *testing.T) {
	h := newLot(t, true)
	service := &picking{h: h, worker: testWorker, reserved: map[string]workerplacement.Reply{}}
	c := newAdmitting(h, service)
	want := workerplacement.Want{Session: "run-1", Generation: 1, Class: "standard", EndBy: h.now.Add(time.Hour)}
	row := c.row()
	c.install(row)
	if err := c.link(row); err != nil {
		t.Fatal(err)
	}
	reply, err := c.placer.Create(t.Context(), want, placedSpec())
	if err != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v, %v", reply, err)
	}
	if err = h.order(h.s, teamA, workercheck.ActionWithdraw, 3, 2); err != nil {
		t.Fatal(err)
	}
	c.install(c.row())
	_, residentOnly, err := c.links.ForResident(c.scope, testWorker)
	if err != nil || !residentOnly {
		t.Fatalf("the link after the withdrawal: resident only %v, %v", residentOnly, err)
	}
	if _, err = c.placer.FirstBoot(t.Context(), "run-1", 1); !errors.Is(err, workerplacement.ErrNotAssigned) {
		t.Fatalf("the first boot on a worker kept for its residents: %v", err)
	}
	if got := h.yard.did(); !slices.Equal(got, []string{"create " + teamA + "-run-1"}) {
		t.Errorf("the engine was asked %v", got)
	}
}
