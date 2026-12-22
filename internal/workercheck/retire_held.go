package workercheck

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	inventoryv1 "github.com/3xDevOps/cloudfield/wire/inventory/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// ActionRetireHeldVM is the action of a RetireHeldVMOrder.
const ActionRetireHeldVM = "retire-held-vm"

// RetireHeldVMOrder is the machine order by which an operator, named as
// Actor, ends WorkerID's record of one VM that no controller can release:
// generation Generation of Session, made by the create CreateID that was
// admitted at AdmissionEpoch, an epoch before Epoch, under another key
// than CurrentController, which is the team's controller at Epoch. It
// counts only while the serve order numbered WithdrawalSeq at Epoch has
// withdrawn the team and no link of the team is open.
type RetireHeldVMOrder struct {
	Version           int         `json:"version"`
	Operator          string      `json:"operator"`
	CellID            string      `json:"cell_id"`
	WorkerID          string      `json:"worker_id"`
	OrderID           string      `json:"order_id"`
	Action            string      `json:"action"`
	TeamID            string      `json:"team_id"`
	Epoch             int64       `json:"epoch"`
	WithdrawalSeq     int64       `json:"withdrawal_seq"`
	Session           string      `json:"session"`
	Generation        int64       `json:"generation"`
	CreateID          string      `json:"create_id"`
	AdmissionEpoch    int64       `json:"admission_epoch"`
	CurrentController string      `json:"current_controller"`
	Actor             string      `json:"actor"`
	IssuedAt          signed.Time `json:"issued_at"`
	NotAfter          signed.Time `json:"not_after"`
}

// HeldVM names the VM an order to retire is for, and who gave the order,
// as the verified order says them. Quarantine names where the VM is put
// aside: it is made from the signed order's digest alone, is the same for
// every delivery of that order, and is one path component.
type HeldVM struct {
	Team       teamkey.Key
	Session    string
	Generation int64
	CreateID   string
	OrderID    string
	Actor      string
	Quarantine string
}

// Refusals of an order to retire a held VM.
var (
	ErrLinked     = errors.New("a link of the team is open on this machine")
	ErrCurrentKey = errors.New("the VM is its team's current controller's to release")
	ErrUncertain  = errors.New("this machine has not seen the team's current controller")
	ErrNotRetired = errors.New("the VM was not put aside, and its record stands")
	ErrRetiring   = errors.New("a held VM of the team is being put aside: no link of the team opens meanwhile")
)

// ErrNothingMoved wraps the error of a quarantine that changed nothing:
// the order that had just bound its team is unbound again.
var ErrNothingMoved = errors.New("nothing of the VM was put aside")

// gated reports whether no link of team may open: an order to retire one
// of its held VMs is being checked or has begun. Its caller holds w.mu.
func (w *Worker) gated(team teamkey.Key) bool {
	_, checking := w.retiring[team]
	_, begun := w.state.Retiring[team.String()]
	return checking || begun
}

// RetireHeldVM takes, from the fleet link, the machine order that ends
// this machine's record of one VM made under a key its team's controller
// no longer has. keys are the placement keys in force for operator at
// now; cellID is the cell the link is for.
//
// It acts only while the withdrawal the order names is the serve order
// held at the team's current epoch, no link of the team is open, the
// record is of exactly the session, generation, create and admission
// epoch named, and the last link this machine checked for the team was of
// the current epoch and of CurrentController, a key the record is not of.
// Anything else is refused and changes nothing.
//
// From those checks on no link of the team opens (ErrRetiring). ready
// then says whether the machine is fit to move the VM, and moves nothing:
// its error is returned and binds nothing. The order is then bound to its
// team with the record it is of, in one write, and quarantine puts the VM
// and its disks aside, deleting nothing, and returns nil only once none
// of it is where a VM is made or counted from. Only then, with the record
// read again, is the record ended and the order written down and
// unbound, in one write.
//
// A quarantine that failed leaves the order bound: the team's links stay
// refused, also after a restart, and only the same signed order is taken
// for the team, which is carried on without its withdrawal being read
// again. The one exception is an error that wraps ErrNothingMoved from
// the call that bound the order, which unbinds it. The same order again,
// once done, returns nil and does nothing. The VM named is returned once
// the order is verified as this machine's, also with an error.
func (w *Worker) RetireHeldVM(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time, ready, quarantine func(context.Context, HeldVM) error) (HeldVM, error) {
	if err := w.here(kind, operator, cellID); err != nil {
		return HeldVM{}, err
	}
	if signed.Kind(kind) != signed.MachineOrder {
		return HeldVM{}, fmt.Errorf("%w: a document of kind %q is no machine order", ErrDocument, kind)
	}
	var o RetireHeldVMOrder
	if err := open(envelope, signed.MachineOrder, keys, &o, func(o *RetireHeldVMOrder) int { return o.Version }); err != nil {
		return HeldVM{}, err
	}
	team, err := teamkey.Parse(o.TeamID)
	switch {
	case err != nil:
		return HeldVM{}, fmt.Errorf("%w: %w", ErrDocument, err)
	case o.Action != ActionRetireHeldVM || o.OrderID == "" || o.Epoch < 1 || o.WithdrawalSeq < 1 || o.Session == "" ||
		o.Generation < 1 || o.CreateID == "" || o.AdmissionEpoch < 1 || o.AdmissionEpoch >= o.Epoch ||
		o.CurrentController == "" || o.Actor == "" || o.IssuedAt.IsZero() || !o.NotAfter.After(o.IssuedAt.Time):
		return HeldVM{}, fmt.Errorf("%w: an order to retire a held VM names its order, withdrawal, session, generation, create, an earlier admission epoch, the current controller, who gave it and an end", ErrDocument)
	}
	if err = w.mine("machine order", o.Operator, o.CellID, o.WorkerID); err != nil {
		return HeldVM{}, err
	}
	digest := sha256.Sum256([]byte(envelope))
	aside := sha256.Sum256(append([]byte("cloudfield retire-held-vm\n"), digest[:]...))
	vm := HeldVM{
		Team: team, Session: o.Session, Generation: o.Generation, CreateID: o.CreateID, OrderID: o.OrderID, Actor: o.Actor,
		Quarantine: "held-" + hex.EncodeToString(aside[:16]),
	}

	// No assignment of the team lands while its VM is put aside.
	w.policy.Lock()
	defer w.policy.Unlock()
	w.mu.Lock()
	done, seen := w.state.Orders[o.OrderID]
	bound, begun := w.state.Retiring[o.TeamID]
	mine := begun && bound.OrderID == o.OrderID && bound.Digest == digest
	switch {
	case seen && done != digest:
		err = fmt.Errorf("%w: machine order %s", ErrConflict, o.OrderID)
	case seen:
	case begun && !mine:
		err = fmt.Errorf("%w: %s, by machine order %s", ErrRetiring, team, bound.OrderID)
	case mine:
		_, err = w.boundVM(bound, team)
	case now.Before(o.IssuedAt.Add(-signed.ClockTolerance)):
		err = fmt.Errorf("%w: machine order", ErrNotYetValid)
	case now.After(o.NotAfter.Add(signed.ClockTolerance)):
		err = fmt.Errorf("%w: machine order", ErrExpired)
	default:
		var at int
		if at, err = w.heldVM(o, team); err == nil {
			bound = HeldRetirement{OrderID: o.OrderID, Digest: digest, Session: o.Session, Generation: o.Generation, CreateID: o.CreateID, Controller: w.state.VMs[at].Controller}
		}
	}
	if err == nil && !seen {
		if w.retiring == nil {
			w.retiring = map[teamkey.Key]struct{}{}
		}
		w.retiring[team] = struct{}{}
	}
	w.mu.Unlock()
	if err != nil || seen {
		return vm, err
	}
	err = ready(ctx, vm)
	w.mu.Lock()
	if err == nil && !mine {
		err = w.update(func(s *State) { put(&s.Retiring, o.TeamID, bound) })
	}
	delete(w.retiring, team)
	w.mu.Unlock()
	if err != nil {
		return vm, err
	}

	moved := quarantine(ctx, vm)
	w.mu.Lock()
	defer w.mu.Unlock()
	if moved != nil {
		err = fmt.Errorf("%w: %w", ErrNotRetired, moved)
		if !mine && errors.Is(moved, ErrNothingMoved) {
			err = errors.Join(err, w.update(func(s *State) { delete(s.Retiring, o.TeamID) }))
		}
		return vm, err
	}
	// Read again: the record that was bound is the one that goes.
	at, err := w.boundVM(bound, team)
	if err != nil {
		return vm, err
	}
	floor := o.TeamID + "/" + o.Session
	return vm, w.update(func(s *State) {
		put(&s.Orders, o.OrderID, digest)
		delete(s.Retiring, o.TeamID)
		if s.Generations[floor] < o.Generation {
			put(&s.Generations, floor, o.Generation)
		}
		w.journal(s, inventoryv1.EventEnd, s.VMs[at], time.Time{})
		s.Ended = append(s.Ended, s.VMs[at])
		s.VMs = slices.Delete(s.VMs, at, at+1)
	})
}

// boundVM is the place in VMs of the one record bound names, while no
// link of the team is open. Its caller holds w.mu.
func (w *Worker) boundVM(bound HeldRetirement, team teamkey.Key) (int, error) {
	for l := range w.links {
		if l.Team == team {
			return -1, fmt.Errorf("%w: %s", ErrLinked, team)
		}
	}
	at := -1
	for i, r := range w.state.VMs {
		if r.Team != team.String() || r.Session != bound.Session {
			continue
		}
		if at >= 0 {
			return -1, fmt.Errorf("%w: %s of %s has more than one record here", ErrUncertain, bound.Session, team)
		}
		at = i
	}
	if at < 0 {
		return -1, fmt.Errorf("%w: %s of %s", ErrNoSuchSession, bound.Session, team)
	}
	if r := w.state.VMs[at]; r.Generation != bound.Generation || r.Grant != bound.CreateID || r.Admission.CreateID != bound.CreateID || r.Controller != bound.Controller {
		return -1, fmt.Errorf("%w: %s of %s is not the record the order began with", ErrUncertain, bound.Session, team)
	}
	return at, nil
}

// heldVM is the place in VMs of the record o names, while everything o
// counts on holds. Its caller holds w.mu.
func (w *Worker) heldVM(o RetireHeldVMOrder, team teamkey.Key) (int, error) {
	held, ok := w.held(o.TeamID)
	if !ok || held.Action != ActionWithdraw || held.Epoch != o.Epoch || held.Seq != o.WithdrawalSeq || w.state.Epochs[o.TeamID] != o.Epoch {
		return -1, fmt.Errorf("%w: the order counts on withdrawal %d at epoch %d of %s, which this machine does not hold now", ErrStale, o.WithdrawalSeq, o.Epoch, team)
	}
	for l := range w.links {
		if l.Team == team {
			return -1, fmt.Errorf("%w: %s", ErrLinked, team)
		}
	}
	var current LinkSeen
	if w.state.Inventory != nil {
		current = w.state.Inventory.Linked[o.TeamID]
	}
	if current.Controller == "" || current.Epoch != o.Epoch || current.Controller != o.CurrentController {
		return -1, fmt.Errorf("%w: %s at epoch %d", ErrUncertain, team, o.Epoch)
	}
	at := -1
	for i, r := range w.state.VMs {
		if r.Team != o.TeamID || r.Session != o.Session {
			continue
		}
		if at >= 0 {
			return -1, fmt.Errorf("%w: %s of %s has more than one record here", ErrUncertain, o.Session, team)
		}
		at = i
	}
	if at < 0 {
		return -1, fmt.Errorf("%w: %s of %s", ErrNoSuchSession, o.Session, team)
	}
	r := w.state.VMs[at]
	switch {
	case r.Controller == "" || r.Controller == current.Controller:
		return -1, fmt.Errorf("%w: %s of %s", ErrCurrentKey, o.Session, team)
	case r.Generation != o.Generation:
		return -1, fmt.Errorf("%w: %s is at generation %d, not %d", ErrGeneration, o.Session, r.Generation, o.Generation)
	case r.Grant != o.CreateID || r.Admission.CreateID != o.CreateID || r.Admission.Epoch != o.AdmissionEpoch:
		return -1, fmt.Errorf("%w: %s generation %d is of another create or admission epoch than the order names", ErrGrant, o.Session, o.Generation)
	}
	return at, nil
}
