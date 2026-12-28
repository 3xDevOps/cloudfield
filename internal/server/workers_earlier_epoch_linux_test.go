//go:build linux

package server

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerlifecycle"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// firstCreateCase is a session on workers that no worker ever made a
// sandbox of, whose first generation the team's controller selected w1
// for and never sent, with no checkout named for it.
type firstCreateCase struct {
	e   *evidenceSite
	run domain.RunID
	// reserved is the reservation of generation 1 as this controller
	// stored it, and create a create of generation through the adapter.
	reserved workerplacement.Reservation
	create   func(generation int64) error
}

func newFirstCreateCase(t *testing.T) *firstCreateCase {
	t.Helper()
	e, _ := newEvidenceSite(t)
	ctx, s := t.Context(), e.s
	s.basePack = func(_ context.Context, _ domain.WorkspaceID, base string, w io.Writer) error {
		_, err := w.Write([]byte("pack of " + base))
		return err
	}
	ws := &domain.Workspace{Name: "proj"}
	if err := s.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err := s.db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	row := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchTUI, Status: domain.RunQueued,
		Branch: "work", BaseBranch: "main", BaseCommit: "c1"}
	if err := s.db.CreateRun(ctx, row); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Session(ctx, row); err != nil {
		t.Fatal(err)
	}
	id := string(row.ID)
	hosts := s.hosts().(workerHosts)
	specAt := func(generation int64) *hostpb.HostSpec {
		t.Helper()
		checkout, err := hosts.Checkout(ctx, id, generation)
		if err != nil {
			t.Fatal(err)
		}
		checkout.Target, checkout.Uid, checkout.Gid = "/work", 1000, 1000
		return &hostpb.HostSpec{Image: "cloudfield/standard:1", CpuLimit: 1.5, MemoryLimitBytes: 2 << 30, Checkouts: []*hostpb.CheckoutStage{checkout}}
	}
	first := specAt(1)
	reserved, err := s.placer.Select(ctx, workerplacement.Want{Session: id, Generation: 1, Class: "std", EndBy: time.Now().Add(time.Hour)}, first)
	if err != nil || reserved.Worker != "w1" {
		t.Fatalf("the selection is %+v, %v; want w1", reserved, err)
	}
	create := func(generation int64) error {
		spec := first
		if generation != 1 {
			spec = specAt(generation)
			// With its pack gone a create stops at its stage, after its
			// worker was selected and before anything is sent.
			if dropErr := s.packs.drop(id, generation); dropErr != nil {
				t.Fatal(dropErr)
			}
		}
		_, callErr := hosts.Call(ctx, "", &hostpb.CallRequest{OpId: "op", Op: "create", RunId: id, Generation: generation, Spec: spec})
		return callErr
	}
	return &firstCreateCase{e: e, run: row.ID, reserved: reserved, create: create}
}

// keep stores r anew, changed by change, as the placer's own store
// would.
func (c *firstCreateCase) keep(t *testing.T, r workerplacement.Reservation, change func(*workerplacement.Reservation)) workerplacement.Reservation {
	t.Helper()
	r.Revision++
	change(&r)
	if err := workerplacement.Dir(filepath.Join(c.e.dir, "workers", "reservations")).Save(r); err != nil {
		t.Fatal(err)
	}
	return r
}

// placement is the session's record.
func (c *firstCreateCase) placement(t *testing.T) store.WorkerPlacement {
	t.Helper()
	p, err := c.e.s.db.WorkerPlacement(t.Context(), c.run)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// unchanged fails unless the reservation of generation 1 reads as old, a
// superseded one, with no checkout named for it.
func (c *firstCreateCase) unchanged(t *testing.T, old workerplacement.Reservation) {
	t.Helper()
	s, id := c.e.s, string(c.run)
	if now, ok, err := s.placer.Superseded(id, 1); err != nil || !ok || now != old {
		t.Fatalf("the reservation of an earlier epoch is now %+v, %v, %v; want it as it was stored", now, ok, err)
	}
	if _, named, err := s.namedCheckout(id, 1); err != nil || named {
		t.Fatalf("a checkout is named for the earlier epoch's generation: %v, %v", named, err)
	}
}

// A first create whose generation an earlier epoch reserved reaches the
// lifecycle through the runtime's own call. Once that create can no
// longer start and nothing was staged for it, the generation is used and
// the next one is reserved under this controller's own epoch. Nothing is
// named, selected or sent for the earlier one.
func TestAFirstCreateMovesOnFromAnEarlierEpochsGeneration(t *testing.T) {
	c := newFirstCreateCase(t)
	s, id := c.e.s, string(c.run)
	old := c.keep(t, c.reserved, func(r *workerplacement.Reservation) { r.Request.Epoch--; r.Closed = true })
	if _, err := s.hosts().(workerHosts).Checkout(t.Context(), string(c.run), 1); err != nil {
		t.Fatalf("retrying the checkout kept for an earlier epoch: %v", err)
	}
	if err := c.create(1); !errors.Is(err, workerplacement.ErrSuperseded) || errors.Is(err, workerlifecycle.ErrUnsettled) {
		t.Fatalf("the create of the earlier epoch's generation = %v; want ErrSuperseded, settled", err)
	}
	if p := c.placement(t); p != (store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1}) {
		t.Fatalf("the session's record is %+v; want it unplaced with generation 1 used", p)
	}
	c.unchanged(t, old)

	if err := c.create(2); err == nil || errors.Is(err, workerplacement.ErrReserved) {
		t.Fatalf("the create of the next generation = %v; want it stopped at its stage", err)
	}
	next, ok, err := s.placer.Reservation(id, 2)
	if err != nil || !ok || next.Worker != "w1" || next.Request.Epoch != old.Request.Epoch+1 || next.Request.CreateID == old.Request.CreateID {
		t.Fatalf("the reservation of the next generation is %+v, %v, %v; want this controller's own on w1", next, ok, err)
	}
	if p := c.placement(t); p != (store.WorkerPlacement{State: store.WorkerPlacing, Generation: 2}) {
		t.Fatalf("the session's record is %+v; want it placing at generation 2", p)
	}
	c.unchanged(t, old)
}

// While an earlier epoch's create may still start the session is held at
// its generation, by the runtime's call and by a reconcile alike. A
// reconcile moves it on once that create can no longer start.
func TestAFirstCreateIsHeldWhileAnEarlierEpochsCreateMayStart(t *testing.T) {
	c := newFirstCreateCase(t)
	s := c.e.s
	old := c.keep(t, c.reserved, func(r *workerplacement.Reservation) { r.Request.Epoch-- })
	placing := store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}
	if err := c.create(1); !errors.Is(err, workerplacement.ErrSuperseded) || !errors.Is(err, workerlifecycle.ErrUnsettled) {
		t.Fatalf("the create of the earlier epoch's generation = %v; want ErrUnsettled of ErrSuperseded", err)
	}
	if p := c.placement(t); p != placing {
		t.Fatalf("the session's record is %+v; want it placing at generation 1", p)
	}
	if _, err := s.lifecycle.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if p := c.placement(t); p != placing {
		t.Fatalf("after a reconcile the session's record is %+v; want it placing at generation 1", p)
	}
	c.unchanged(t, old)

	closed := c.keep(t, old, func(r *workerplacement.Reservation) { r.Closed = true })
	if _, err := s.lifecycle.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if p := c.placement(t); p != (store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1}) {
		t.Fatalf("after a reconcile the session's record is %+v; want it unplaced with generation 1 used", p)
	}
	c.unchanged(t, closed)
}

// That no record is kept of an earlier epoch's checkout shows nothing: a
// record goes when a later generation's checkout is answered and when a
// release is confirmed, and state may be incomplete. Only a checkout
// that was answered and never named shows that nothing was staged, so
// with no record the session is held, though the create can no longer
// start.
func TestAFirstCreateIsHeldWhereNoCheckoutRecordIsKept(t *testing.T) {
	c := newFirstCreateCase(t)
	s, id := c.e.s, string(c.run)
	old := c.keep(t, c.reserved, func(r *workerplacement.Reservation) { r.Request.Epoch--; r.Closed = true })
	if err := os.RemoveAll(filepath.Join(s.packs.dir, id)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.hosts().(workerHosts).Checkout(t.Context(), id, 1); !errors.Is(err, workerplacement.ErrSuperseded) {
		t.Fatalf("retrying the checkout of an earlier epoch with no record: %v", err)
	}
	if err := c.create(1); !errors.Is(err, workerplacement.ErrSuperseded) || !errors.Is(err, workerlifecycle.ErrUnsettled) {
		t.Fatalf("the create with no checkout record kept = %v; want ErrUnsettled of ErrSuperseded", err)
	}
	if p := c.placement(t); p != (store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}) {
		t.Fatalf("the session's record is %+v; want it placing at generation 1", p)
	}
	c.unchanged(t, old)
}

// A started sandbox the team's controller made at an earlier epoch is
// read, to take it off its worker, only under the key this controller
// holds and only on its worker's own record of exactly that create at
// the epoch it was admitted at. The reader of this controller's own
// creates refuses it as before, and a stop is the only call that ever
// leaves for it: it is never booted. The stop ends the route kept for
// the sandbox, and nothing takes its streams again.
func TestAnEarlierEpochsSandboxIsReadOnlyOnItsWorkersRecord(t *testing.T) {
	for name, c := range map[string]struct {
		stored func(*workerplacement.Reservation)
		record func(*workercheck.Admission)
		read   bool
	}{
		"the same key and its worker's record of it": {read: true},
		"another key":                  {stored: func(r *workerplacement.Reservation) { r.Request.Controller = "another-key" }},
		"never first started":          {stored: func(r *workerplacement.Reservation) { r.Boot.State = "" }},
		"a record at this epoch":       {record: func(a *workercheck.Admission) { a.Epoch++ }},
		"a record of another create":   {record: func(a *workercheck.Admission) { a.CreateID = "another-create" }},
		"a record under another order": {record: func(a *workercheck.Admission) { a.Seq++ }},
	} {
		t.Run(name, func(t *testing.T) {
			p := newParkedCase(t)
			s := p.e.s
			made, ok, err := s.placer.Reservation(p.id, 1)
			statement, selected := made.Statement()
			if err != nil || !ok || !selected {
				t.Fatalf("the first sandbox's reservation is %+v, %v, %v", made, ok, err)
			}
			p.keep(t, made, func(r *workerplacement.Reservation) {
				r.Request.Epoch--
				if c.stored != nil {
					c.stored(r)
				}
			})
			old, ok, err := s.placer.Superseded(p.id, 1)
			if err != nil || !ok {
				t.Fatalf("the reservation of an earlier epoch: %v, %v", ok, err)
			}
			admission := workercheck.Admission{
				Under: workercheck.UnderOrder, GrantID: made.OrderRef, Epoch: statement.Epoch - 1, Seq: statement.Seq,
				CreateID: statement.CreateID, CreatedAt: signed.At(time.Now()),
			}
			if c.record != nil {
				c.record(&admission)
			}
			p.lost.set(func(l *linkEnd) { l.admitted[linkMade(p.id, 1)] = admission })

			if _, err = s.admitted(p.ctx, p.id, 1); !errors.Is(err, workerplacement.ErrSuperseded) {
				t.Fatalf("the reader of this controller's own creates = %v; want ErrSuperseded", err)
			}
			got, err := s.earlierAdmitted(p.ctx, p.run, 1)
			if c.read != (err == nil) {
				t.Fatalf("the earlier epoch's sandbox was read as %+v, %v", got, err)
			}
			if c.read && (got.Statement.Epoch != statement.Epoch-1 || got.Statement.CreateID != statement.CreateID || got.OrderRef != made.OrderRef || got.Admission.CreateID != statement.CreateID) {
				t.Fatalf("the earlier epoch's sandbox was read as %+v; want the create as it was stored", got)
			}

			want := "create boot"
			_ = p.call("stop", 1, nil)
			if c.read {
				want += " stop"
			}
			if err = p.call("boot", 1, nil); !errors.Is(err, workerplacement.ErrSuperseded) {
				t.Fatalf("a boot of the earlier epoch's sandbox = %v; want ErrSuperseded", err)
			}
			if _, err = s.placer.FirstBoot(p.ctx, p.id, 1); !errors.Is(err, workerplacement.ErrSuperseded) {
				t.Fatalf("a first boot of the earlier epoch's sandbox = %v; want ErrSuperseded", err)
			}
			if calls, _ := p.lost.took(); calls != want {
				t.Fatalf("w0 took the calls %q; want %q", calls, want)
			}
			s.routes.mu.Lock()
			route, routed := s.routes.routes[p.id]
			s.routes.mu.Unlock()
			if !routed || route.Generation != 1 || route.Stopped != c.read {
				t.Fatalf("the route kept for the sandbox is %+v, %v; want it stopped only by the stop", route, routed)
			}
			if err = s.routes.Routed(p.ctx, p.run, "w0", 1); !errors.Is(err, workerplacement.ErrSuperseded) {
				t.Fatalf("taking the streams of the earlier epoch's sandbox again = %v; want ErrSuperseded", err)
			}
			if now, stored, readErr := s.placer.Superseded(p.id, 1); readErr != nil || !stored || now != old {
				t.Fatalf("the reservation of an earlier epoch is now %+v, %v, %v; want it as it was stored", now, stored, readErr)
			}
		})
	}
}
