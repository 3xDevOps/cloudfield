package workercheck

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const heldTeam = "taaaaaaaaaaaa"

var (
	firstController   = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, ed25519.PublicKeySize))
	currentController = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{2}, ed25519.PublicKeySize))
)

func heldRecord(team, session, controller string, generation, epoch int64) VMRecord {
	return VMRecord{
		Team: team, Session: session, Controller: controller, Kind: "session", Class: "standard", Generation: generation, Grant: "create0000000001",
		Admission: Admission{Under: UnderOrder, GrantID: "order-ref", Epoch: epoch, Seq: 1, CreateID: "create0000000001", CreatedAt: signed.At(t0)},
	}
}

// heldWorld is a worker whose team was withdrawn at epoch 2, by the
// order numbered 3, with no link open. The team's controller at that
// epoch, which the worker last checked a link of, holds another key than
// the one run-1 and run-2 were made under at epoch 1. run-3 is that
// controller's own, and another team has a run-1 of the first key too.
type heldWorld struct {
	t     *testing.T
	s     signers
	store FileStore
	w     *Worker
	// asked is each VM the worker asked to have put aside.
	asked []HeldVM
	// aside answers each such ask, after during has run, and unready
	// the question before it.
	aside, unready error
	during         func()
	// now is the time each order is handed over at.
	now time.Time
}

func newHeldWorld(t *testing.T, edit func(*State)) *heldWorld {
	t.Helper()
	h := &heldWorld{t: t, s: keys(t), store: FileStore{Path: filepath.Join(t.TempDir(), "worker.json")}, now: t0}
	state := State{
		Epochs: map[string]int64{heldTeam: 2, otherTeam: 2},
		Serve: map[string]ServeOrder{heldTeam: {
			Version: 1, Operator: "o", CellID: "c", WorkerID: "w", TeamID: heldTeam, Epoch: 2, Action: ActionWithdraw, Seq: 3, IssuedAt: signed.At(t0),
		}},
		VMs: []VMRecord{
			heldRecord(heldTeam, "run-1", firstController, 2, 1),
			heldRecord(heldTeam, "run-2", firstController, 1, 1),
			heldRecord(heldTeam, "run-3", currentController, 1, 2),
			heldRecord(otherTeam, "run-1", firstController, 2, 1),
		},
		Inventory: &InventoryJournal{Linked: map[string]LinkSeen{heldTeam: {Controller: currentController, Epoch: 2}}},
	}
	if edit != nil {
		edit(&state)
	}
	if err := h.store.Save(state); err != nil {
		t.Fatal(err)
	}
	h.start()
	return h
}

// start is the worker as it starts over what its file holds.
func (h *heldWorld) start() {
	h.t.Helper()
	cfg := h.s.config(h.store)
	cfg.InventoryClock = func() time.Time { return h.now }
	w, err := New(cfg)
	if err != nil {
		h.t.Fatal(err)
	}
	h.w = w
}

// order is the signed order to retire run-1 as the world holds it, once
// change has had its say.
func (h *heldWorld) order(change func(*RetireHeldVMOrder)) string {
	o := RetireHeldVMOrder{
		Version: 1, Operator: "o", CellID: "c", WorkerID: "w", OrderID: "retire-1", Action: ActionRetireHeldVM, TeamID: heldTeam, Epoch: 2,
		WithdrawalSeq: 3, Session: "run-1", Generation: 2, CreateID: "create0000000001", AdmissionEpoch: 1, CurrentController: currentController,
		Actor: "operator-7", IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
	}
	if change != nil {
		change(&o)
	}
	return checktest.Sign(h.s.placement, signed.MachineOrder, o)
}

func (h *heldWorld) retire(envelope string) (HeldVM, error) {
	return h.w.RetireHeldVM(context.Background(), "o", "c", string(signed.MachineOrder), envelope,
		[]ed25519.PublicKey{h.s.placement.Public().(ed25519.PublicKey)}, h.now, func(context.Context, HeldVM) error { return h.unready }, func(_ context.Context, vm HeldVM) error {
			h.asked = append(h.asked, vm)
			if h.during != nil {
				h.during()
			}
			return h.aside
		})
}

// stored is the worker's file as it is now.
func (h *heldWorld) stored() []byte {
	h.t.Helper()
	raw, err := os.ReadFile(h.store.Path)
	if err != nil {
		h.t.Fatal(err)
	}
	return raw
}

func (h *heldWorld) state() State {
	h.t.Helper()
	state, err := h.store.Load()
	if err != nil {
		h.t.Fatal(err)
	}
	return state
}

func recorded(records []VMRecord, team, session string) bool {
	return slices.ContainsFunc(records, func(r VMRecord) bool { return r.Team == team && r.Session == session })
}

var quarantineName = regexp.MustCompile(`^held-[0-9a-f]{32}$`)

// An order to retire a held VM ends that VM's record alone, once the VM
// was put aside: the team's other sessions, its current controller's VM
// and the other team's session of the same name stand. The end is kept
// with the generation's floor, and the same order again, also after a
// restart, does nothing.
func TestAHeldVMIsRetiredOnceAndAlone(t *testing.T) {
	h := newHeldWorld(t, nil)
	envelope := h.order(nil)
	vm, err := h.retire(envelope)
	if err != nil {
		t.Fatal(err)
	}
	want := HeldVM{Team: heldTeam, Session: "run-1", Generation: 2, CreateID: "create0000000001", OrderID: "retire-1", Actor: "operator-7", Quarantine: vm.Quarantine}
	if vm != want || !quarantineName.MatchString(vm.Quarantine) || !slices.Equal(h.asked, []HeldVM{want}) {
		t.Fatalf("the VM retired is %+v, and %+v were put aside; want %+v once", vm, h.asked, want)
	}
	state := h.state()
	if recorded(state.VMs, heldTeam, "run-1") || !recorded(state.Ended, heldTeam, "run-1") {
		t.Errorf("run-1 is not ended: records %+v, ended %+v", state.VMs, state.Ended)
	}
	for _, kept := range [][2]string{{heldTeam, "run-2"}, {heldTeam, "run-3"}, {otherTeam, "run-1"}} {
		if !recorded(state.VMs, kept[0], kept[1]) {
			t.Errorf("%s of %s lost its record", kept[1], kept[0])
		}
	}
	if len(state.VMs) != 3 || len(state.Ended) != 1 || state.Generations[heldTeam+"/run-1"] != 2 {
		t.Errorf("after the retirement: %d records, %d ended, floor %d", len(state.VMs), len(state.Ended), state.Generations[heldTeam+"/run-1"])
	}
	if state.Inventory == nil || state.Inventory.Gap != "" || len(state.Inventory.Events) != 1 {
		t.Errorf("the journal after the retirement: %+v", state.Inventory)
	}
	if _, done := state.Orders["retire-1"]; !done {
		t.Error("the order is not written down")
	}

	after := h.stored()
	for _, when := range []string{"again", "after a restart"} {
		if again, againErr := h.retire(envelope); againErr != nil || again != want {
			t.Errorf("the same order %s: %+v, %v", when, again, againErr)
		}
		h.start()
	}
	if len(h.asked) != 1 || !bytes.Equal(h.stored(), after) {
		t.Errorf("the same order again put %d VMs aside or wrote the file", len(h.asked))
	}
	other := h.order(func(o *RetireHeldVMOrder) { o.Session, o.Generation = "run-2", 1 })
	if _, err = h.retire(other); !errors.Is(err, ErrConflict) {
		t.Errorf("another order under the same id: %v", err)
	}
	if len(h.asked) != 1 || !bytes.Equal(h.stored(), after) {
		t.Error("another order under the same id put a VM aside or wrote the file")
	}
}

// Every order that is not exactly of a held VM this machine can tell is
// displaced is refused, puts nothing aside and writes nothing.
func TestAnOrderToRetireIsRefusedUnlessEverythingItCountsOnHolds(t *testing.T) {
	type refusal struct {
		name  string
		state func(*State)
		order func(*RetireHeldVMOrder)
		world func(*heldWorld)
		want  error
	}
	cases := []refusal{
		{name: "another worker", order: func(o *RetireHeldVMOrder) { o.WorkerID = "w2" }, want: ErrScope},
		{name: "another cell", order: func(o *RetireHeldVMOrder) { o.CellID = "c2" }, want: ErrScope},
		{name: "another operator", order: func(o *RetireHeldVMOrder) { o.Operator = "o2" }, want: ErrScope},
		{name: "a team that is not withdrawn here", order: func(o *RetireHeldVMOrder) { o.TeamID = otherTeam }, want: ErrStale},
		{name: "a team assigned again", state: func(s *State) {
			o := s.Serve[heldTeam]
			o.Action, o.Seq, o.Address = ActionAssign, 4, "a:1"
			s.Serve[heldTeam] = o
		}, want: ErrStale},
		{name: "a team removed", state: func(s *State) { s.Removed = map[string]string{heldTeam: "remove-1"} }, want: ErrStale},
		{name: "another withdrawal", order: func(o *RetireHeldVMOrder) { o.WithdrawalSeq = 2 }, want: ErrStale},
		{name: "another epoch", order: func(o *RetireHeldVMOrder) { o.Epoch = 3 }, want: ErrStale},
		{name: "an epoch raised here", state: func(s *State) { s.Epochs[heldTeam] = 3 }, want: ErrStale},
		{name: "a link of the team open", world: func(h *heldWorld) {
			h.w.links[&Link{Team: heldTeam, Controller: currentController, Epoch: 2}] = struct{}{}
		}, want: ErrLinked},
		{name: "no journal of links", state: func(s *State) { s.Inventory = nil }, want: ErrUncertain},
		{name: "no link of the team seen", state: func(s *State) { s.Inventory.Linked = nil }, want: ErrUncertain},
		{name: "the last link at an old epoch", state: func(s *State) { s.Inventory.Linked[heldTeam] = LinkSeen{Controller: currentController, Epoch: 1} }, want: ErrUncertain},
		{name: "the last link of the first key", state: func(s *State) {
			s.Inventory.Linked[heldTeam] = LinkSeen{Controller: firstController, Epoch: 2}
		}, want: ErrUncertain},
		{name: "another current controller named", order: func(o *RetireHeldVMOrder) { o.CurrentController = firstController }, want: ErrUncertain},
		{name: "two records of the session", state: func(s *State) {
			s.VMs = append(s.VMs, heldRecord(heldTeam, "run-1", currentController, 3, 2))
		}, want: ErrUncertain},
		{name: "no such session", order: func(o *RetireHeldVMOrder) { o.Session = "run-9" }, want: ErrNoSuchSession},
		{name: "the current controller's VM", order: func(o *RetireHeldVMOrder) { o.Session, o.Generation = "run-3", 1 }, want: ErrCurrentKey},
		{name: "reclaimed before another controller linked", state: func(s *State) { s.VMs[0].OwnEpoch = 2 }, want: ErrCurrentKey},
		{name: "a record of no controller", state: func(s *State) { s.VMs[0].Controller = "" }, want: ErrCurrentKey},
		{name: "another generation", order: func(o *RetireHeldVMOrder) { o.Generation = 3 }, want: ErrGeneration},
		{name: "another create", order: func(o *RetireHeldVMOrder) { o.CreateID = "create0000000002" }, want: ErrGrant},
		{name: "a record of another create", state: func(s *State) { s.VMs[0].Grant = "create0000000002" }, want: ErrGrant},
		{name: "another admission epoch", state: func(s *State) { s.VMs[0].Admission.Epoch = 2 }, want: ErrGrant},
		{name: "an admission epoch that is not earlier", order: func(o *RetireHeldVMOrder) { o.AdmissionEpoch = 2 }, want: ErrDocument},
		{name: "no actor", order: func(o *RetireHeldVMOrder) { o.Actor = "" }, want: ErrDocument},
		{name: "no order id", order: func(o *RetireHeldVMOrder) { o.OrderID = "" }, want: ErrDocument},
		{name: "no current controller", order: func(o *RetireHeldVMOrder) { o.CurrentController = "" }, want: ErrDocument},
		{name: "the action of a team's removal", order: func(o *RetireHeldVMOrder) { o.Action = ActionRemoveTeam }, want: ErrDocument},
		{name: "another version", order: func(o *RetireHeldVMOrder) { o.Version = 2 }, want: ErrDocument},
		{name: "a team key that is none", order: func(o *RetireHeldVMOrder) { o.TeamID = "team" }, want: ErrDocument},
		{name: "exact deadline", world: func(h *heldWorld) { h.now = t0.Add(time.Hour) }, want: ErrExpired},
		{name: "expired", order: func(o *RetireHeldVMOrder) {
			o.IssuedAt, o.NotAfter = signed.At(t0.Add(-3*time.Hour)), signed.At(t0.Add(-2*time.Hour))
		}, want: ErrExpired},
		{name: "not yet valid", order: func(o *RetireHeldVMOrder) {
			o.IssuedAt, o.NotAfter = signed.At(t0.Add(2*time.Hour)), signed.At(t0.Add(3*time.Hour))
		}, want: ErrNotYetValid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHeldWorld(t, c.state)
			if c.world != nil {
				c.world(h)
			}
			before := h.stored()
			vm, err := h.retire(h.order(c.order))
			if !errors.Is(err, c.want) {
				t.Errorf("the order: %+v, %v; want %v", vm, err, c.want)
			}
			if len(h.asked) != 0 || !bytes.Equal(h.stored(), before) {
				t.Errorf("a refused order put %d VMs aside or wrote the file", len(h.asked))
			}
		})
	}
}

// An order is a machine order under a placement key and nothing else, and
// neither it nor a team's removal is read as the other.
func TestAnOrderToRetireIsNoOtherDocument(t *testing.T) {
	h := newHeldWorld(t, nil)
	before := h.stored()
	placement := []ed25519.PublicKey{h.s.placement.Public().(ed25519.PublicKey)}
	nothing := func(context.Context, HeldVM) error {
		t.Error("a VM was put aside")
		return nil
	}
	o := RetireHeldVMOrder{
		Version: 1, Operator: "o", CellID: "c", WorkerID: "w", OrderID: "retire-1", Action: ActionRetireHeldVM, TeamID: heldTeam, Epoch: 2,
		WithdrawalSeq: 3, Session: "run-1", Generation: 2, CreateID: "create0000000001", AdmissionEpoch: 1, CurrentController: currentController,
		Actor: "operator-7", IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
	}
	remove := checktest.Sign(h.s.placement, signed.MachineOrder, RemoveTeamOrder{
		Version: 1, Operator: "o", CellID: "c", WorkerID: "w", OrderID: "remove-1", Action: ActionRemoveTeam, TeamID: heldTeam, Epoch: 2, WithdrawalSeq: 3,
		IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
	})
	for _, c := range []struct{ name, kind, envelope string }{
		{"under an identity key", string(signed.MachineOrder), checktest.Sign(h.s.identity, signed.MachineOrder, o)},
		{"signed as a serve order", string(signed.ServeOrder), checktest.Sign(h.s.placement, signed.ServeOrder, o)},
		{"handed over as a serve order", string(signed.ServeOrder), h.order(nil)},
		{"the order that removes a team", string(signed.MachineOrder), remove},
	} {
		if _, err := h.w.RetireHeldVM(context.Background(), "o", "c", c.kind, c.envelope, placement, t0, nothing, nothing); !errors.Is(err, ErrDocument) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if err := h.w.RemoveTeam(context.Background(), "o", "c", string(signed.MachineOrder), h.order(nil), placement, t0); !errors.Is(err, ErrDocument) {
		t.Errorf("an order to retire a VM read as a team's removal: %v", err)
	}
	// The team's removal is as it was: refused for the VMs still here.
	if err := h.w.RemoveTeam(context.Background(), "o", "c", string(signed.MachineOrder), remove, placement, t0); !errors.Is(err, ErrResident) {
		t.Errorf("the team's removal with its VMs here: %v", err)
	}
	if !bytes.Equal(h.stored(), before) {
		t.Error("a document that is no order to retire wrote the file")
	}
}

func TestRetirementDeliveryExpiresEvenAfterARestart(t *testing.T) {
	for _, phase := range []string{"bound", "done"} {
		t.Run(phase, func(t *testing.T) {
			h := newHeldWorld(t, nil)
			envelope := h.order(nil)
			if phase == "bound" {
				h.aside = errors.New("interrupted")
			}
			if _, err := h.retire(envelope); !errors.Is(err, h.aside) {
				t.Fatal(err)
			}
			before := h.stored()
			h.start()
			h.aside = nil
			for _, elapsed := range []time.Duration{time.Hour, time.Hour + time.Second, 2 * time.Hour} {
				h.now = t0.Add(elapsed)
				if _, err := h.retire(envelope); !errors.Is(err, ErrExpired) {
					t.Errorf("delivery after %v: %v, want expired", elapsed, err)
				}
				if len(h.asked) != 1 || !bytes.Equal(before, h.stored()) {
					t.Fatal("expired delivery moved the VM or wrote the file")
				}
			}
		})
	}
}

// A machine that is not fit to move the VM, and a move that changed
// nothing, bind nothing. A move that failed otherwise leaves the order
// bound to its team: no other order to retire is taken for the team, and
// after a restart the same order ends what it began, for the same place
// aside, while it is still valid.
func TestARetirementCutShortStaysBoundUntilItsOwnOrderEndsIt(t *testing.T) {
	h := newHeldWorld(t, nil)
	envelope, before := h.order(nil), h.stored()
	h.unready = errors.New("the team's VMs are not frozen")
	if _, err := h.retire(envelope); !errors.Is(err, h.unready) {
		t.Fatalf("an order on a machine that is not fit to move the VM: %v", err)
	}
	if len(h.asked) != 0 || !bytes.Equal(h.stored(), before) {
		t.Errorf("a machine that is not fit put %d VMs aside or wrote the file", len(h.asked))
	}

	h.unready, h.aside = nil, fmt.Errorf("%w: the VM's unit is up", ErrNothingMoved)
	if _, err := h.retire(envelope); !errors.Is(err, ErrNotRetired) {
		t.Fatalf("an order whose VM was not put aside: %v", err)
	}
	if state := h.state(); len(state.Retiring) != 0 || !recorded(state.VMs, heldTeam, "run-1") || len(state.Orders) != 0 {
		t.Errorf("a move that changed nothing left the order bound, ended the record or wrote the order down: %+v", state.Retiring)
	}

	h.aside = errors.New("the disks did not move")
	if _, err := h.retire(envelope); !errors.Is(err, ErrNotRetired) {
		t.Fatalf("an order whose disks did not move: %v", err)
	}
	state := h.state()
	if bound := state.Retiring[heldTeam]; bound.OrderID != "retire-1" || bound.Session != "run-1" || bound.Generation != 2 || bound.Controller != firstController {
		t.Fatalf("a move that failed left the order bound as %+v", state.Retiring)
	}
	if !recorded(state.VMs, heldTeam, "run-1") || len(state.Orders) != 0 {
		t.Error("a move that failed ended the record or wrote the order down")
	}

	other := h.order(func(o *RetireHeldVMOrder) { o.OrderID, o.Session, o.Generation = "retire-2", "run-2", 1 })
	h.start()
	if _, err := h.retire(other); !errors.Is(err, ErrRetiring) {
		t.Errorf("another order for the team while one is bound, after a restart: %v", err)
	}
	h.aside, h.now = nil, t0.Add(time.Hour-time.Second)
	if _, err := h.retire(envelope); err != nil {
		t.Fatalf("the bound order again after a restart: %v", err)
	}
	if len(h.asked) != 3 || h.asked[0] != h.asked[1] || h.asked[1] != h.asked[2] {
		t.Errorf("the VM was put aside as %+v", h.asked)
	}
	state = h.state()
	if len(state.Retiring) != 0 || recorded(state.VMs, heldTeam, "run-1") || len(state.VMs) != 3 || !recorded(state.Ended, heldTeam, "run-1") {
		t.Errorf("after the bound order ended: bound %+v, records %+v", state.Retiring, state.VMs)
	}
	h.now = t0.Add(2 * time.Hour)
	if _, err := h.retire(other); !errors.Is(err, ErrExpired) {
		t.Errorf("an order that begins after its end: %v", err)
	}
	h.now = t0
	if _, err := h.retire(other); err != nil {
		t.Errorf("the team's other held VM, once the first is retired: %v", err)
	}
}

// From an order's first checks until its VM's record is ended, or the
// order failed with nothing moved, no link of the team opens, by either
// way a link opens. An order whose move failed keeps them shut, also
// after a restart. Before and after, the withdrawn team's controller
// links as it did.
func TestNoLinkOfTheTeamOpensWhileItsHeldVMIsPutAside(t *testing.T) {
	h := newHeldWorld(t, func(s *State) {
		delete(s.Epochs, heldTeam)
		s.Serve, s.Inventory.Linked = nil, nil
	})
	identity := []ed25519.PublicKey{h.s.identity.Public().(ed25519.PublicKey)}
	serve := func(epoch, seq int64, action, address string) string {
		return checktest.Sign(h.s.identity, signed.ServeOrder, ServeOrder{
			Version: 1, Operator: "o", CellID: "c", WorkerID: "w", TeamID: heldTeam, Epoch: epoch, Action: action, Address: address, Seq: seq, IssuedAt: signed.At(t0),
		})
	}
	take := func(order string) error {
		return h.w.ApplyAssignment(context.Background(), "o", "c", string(signed.ServeOrder), order, identity, t0)
	}
	withdrawal := serve(2, 3, ActionWithdraw, "")
	for _, order := range []string{serve(2, 2, ActionAssign, "a:1"), withdrawal} {
		if err := take(order); err != nil {
			t.Fatal(err)
		}
	}
	at := slices.IndexFunc(h.w.DialTargets(), func(target DialTarget) bool { return target.Team == heldTeam })
	if at < 0 {
		t.Fatal("the withdrawn team has no controller to dial")
	}
	target := h.w.DialTargets()[at]
	certificate := checktest.Sign(h.s.identity, signed.TeamCertificate, TeamCertificate{
		Version: 1, Operator: "o", CellID: "c", TeamID: heldTeam, Epoch: 2, PublicKey: currentController,
		IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
	})
	key := bytes.Repeat([]byte{2}, ed25519.PublicKeySize)
	links := func(when string) {
		t.Helper()
		l, _, err := h.w.OpenLinkFor(target, certificate, key, t0)
		if err != nil {
			t.Fatalf("a link of the withdrawn team %s: %v", when, err)
		}
		h.w.CloseLink(l)
	}
	links("before the order")

	refused := func() {
		var opening sync.WaitGroup
		opening.Go(func() {
			if l, _, err := h.w.OpenLinkFor(target, certificate, key, t0); !errors.Is(err, ErrRetiring) {
				t.Errorf("a link dialed while the VM is put aside: %v, %v", l, err)
			}
		})
		opening.Go(func() {
			if l, _, err := h.w.OpenLink(certificate, key, t0); !errors.Is(err, ErrRetiring) {
				t.Errorf("a link opened while the VM is put aside: %v, %v", l, err)
			}
		})
		opening.Wait()
	}
	h.during = refused
	envelope := h.order(nil)
	h.aside = fmt.Errorf("%w: the VM's unit is up", ErrNothingMoved)
	if _, err := h.retire(envelope); !errors.Is(err, ErrNotRetired) {
		t.Fatalf("an order whose VM was not put aside: %v", err)
	}
	links("after an order that moved nothing")

	h.aside = errors.New("the disks did not move")
	if _, err := h.retire(envelope); !errors.Is(err, ErrNotRetired) {
		t.Fatalf("an order whose disks did not move: %v", err)
	}
	refused()
	h.start()
	refused()
	// The withdrawal the order began under stands: it is taken again,
	// and no order after it.
	if err := take(withdrawal); err != nil {
		t.Errorf("the withdrawal again while the order is bound: %v", err)
	}
	for _, order := range []string{serve(2, 4, ActionAssign, "a:1"), serve(3, 4, ActionAssign, "a:1"), serve(2, 4, ActionWithdraw, "")} {
		if err := take(order); !errors.Is(err, ErrRetiring) {
			t.Errorf("a later serve order while the order is bound: %v", err)
		}
	}

	h.aside = nil
	if _, err := h.retire(envelope); err != nil {
		t.Fatalf("the order again: %v", err)
	}
	links("after the retirement")
	if len(h.asked) != 3 {
		t.Errorf("the VM was put aside %d times", len(h.asked))
	}
}
