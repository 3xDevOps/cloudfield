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

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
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
// refused, also after a restart, the team takes no other serve order, and
// only the same signed order is taken for the team, before its deadline
// and under all the same checks. An error wrapping ErrNothingMoved from
// the call that bound the order unbinds it. A completed order delivered
// again before expiry does nothing. The VM named is returned once
// the order is verified as this machine's, also with an error.
func (w *Worker) RetireHeldVM(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time, ready, quarantine func(context.Context, HeldVM) error) (HeldVM, error) {
	if err := w.here(kind, operator, cellID); err != nil {
		return HeldVM{}, err
	}
	if signed.Kind(kind) != signed.MachineOrder {
		return HeldVM{}, fmt.Errorf("%w: a document of kind %q is no machine order", ErrDocument, kind)
	}
	o, team, vm, digest, err := w.heldOrder(envelope, keys)
	if err != nil {
		return HeldVM{}, err
	}

	validAt := func(at time.Time) error {
		switch {
		case at.Before(o.IssuedAt.Add(-signed.ClockTolerance)):
			return fmt.Errorf("%w: machine order", ErrNotYetValid)
		case !at.Before(o.NotAfter.Time):
			return fmt.Errorf("%w: machine order", ErrExpired)
		}
		return nil
	}
	if err = validAt(now); err != nil {
		return vm, err
	}
	clock := w.cfg.InventoryClock
	if clock == nil {
		clock = time.Now
	}
	check := func() (time.Time, error) {
		at := clock()
		if checkErr := validAt(at); checkErr != nil {
			return at, checkErr
		}
		if at.Before(now) {
			if _, _, _, _, checkErr := w.heldOrder(envelope, w.cfg.Placement(at)); checkErr != nil {
				return at, checkErr
			}
			at = now
		}
		if _, _, _, _, checkErr := w.heldOrder(envelope, w.cfg.Placement(at)); checkErr != nil {
			return at, checkErr
		}
		current := clock()
		if checkErr := validAt(current); checkErr != nil {
			return current, checkErr
		}
		if !current.Equal(at) {
			if _, _, _, _, checkErr := w.heldOrder(envelope, w.cfg.Placement(current)); checkErr != nil {
				return current, checkErr
			}
		}
		if current.After(at) {
			at = current
		}
		now = at
		return at, nil
	}

	// No assignment of the team lands while its VM is put aside.
	w.policy.Lock()
	defer w.policy.Unlock()
	w.mu.Lock()
	if _, err = check(); err != nil {
		w.mu.Unlock()
		return vm, err
	}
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
		_, err = w.heldAs(o, team, bound.Controller)
	default:
		var at int
		if at, err = w.heldAs(o, team, ""); err == nil {
			bound = HeldRetirement{
				OrderID: o.OrderID, Digest: digest, Session: o.Session, Generation: o.Generation, CreateID: o.CreateID,
				Controller: w.state.VMs[at].Controller, Envelope: envelope,
			}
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
	if err = ready(ctx, vm); err != nil {
		err = fmt.Errorf("%w: %w", ErrNotRetired, err)
	}
	w.mu.Lock()
	if err == nil {
		_, err = w.heldAs(o, team, bound.Controller)
	}
	var at time.Time
	if err == nil {
		at, err = check()
	}
	if err == nil && !mine {
		bound.BoundAt = at.UTC()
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
	return vm, w.retired(o, team, digest, bound.Controller)
}

// retired ends the record o names, read again as the record of controller
// that the order was bound with, and writes the order down and unbinds
// it, in one write. Its caller holds w.mu.
func (w *Worker) retired(o RetireHeldVMOrder, team teamkey.Key, digest [32]byte, controller string) error {
	at, err := w.heldAs(o, team, controller)
	if err != nil {
		return err
	}
	floor := o.TeamID + "/" + o.Session
	return w.update(func(s *State) {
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

// heldOrder reads envelope as an order to retire a held VM of this
// machine, signed under one of keys, with the VM it names and the digest
// of the signed order. It checks no time and nothing this machine stores.
func (w *Worker) heldOrder(envelope string, keys []ed25519.PublicKey) (RetireHeldVMOrder, teamkey.Key, HeldVM, [32]byte, error) {
	var o RetireHeldVMOrder
	if err := open(envelope, signed.MachineOrder, keys, &o, func(o *RetireHeldVMOrder) int { return o.Version }); err != nil {
		return o, "", HeldVM{}, [32]byte{}, err
	}
	team, err := teamkey.Parse(o.TeamID)
	switch {
	case err != nil:
		return o, "", HeldVM{}, [32]byte{}, fmt.Errorf("%w: %w", ErrDocument, err)
	case o.Action != ActionRetireHeldVM || o.OrderID == "" || o.Epoch < 1 || o.WithdrawalSeq < 1 || o.Session == "" ||
		o.Generation < 1 || o.CreateID == "" || o.AdmissionEpoch < 1 || o.AdmissionEpoch >= o.Epoch ||
		o.CurrentController == "" || o.Actor == "" || o.IssuedAt.IsZero() || !o.NotAfter.After(o.IssuedAt.Time):
		return o, "", HeldVM{}, [32]byte{}, fmt.Errorf("%w: an order to retire a held VM names its order, withdrawal, session, generation, create, an earlier admission epoch, the current controller, who gave it and an end", ErrDocument)
	}
	if err = w.mine("machine order", o.Operator, o.CellID, o.WorkerID); err != nil {
		return o, "", HeldVM{}, [32]byte{}, err
	}
	digest := sha256.Sum256([]byte(envelope))
	aside := sha256.Sum256(append([]byte("cloudfield retire-held-vm\n"), digest[:]...))
	return o, team, HeldVM{
		Team: team, Session: o.Session, Generation: o.Generation, CreateID: o.CreateID, OrderID: o.OrderID, Actor: o.Actor,
		Quarantine: "held-" + hex.EncodeToString(aside[:16]),
	}, digest, nil
}

// ErrNotBegun is a team with no order to retire a held VM that this
// machine can finish by itself.
var ErrNotBegun = errors.New("no order to retire a held VM of the team began here with its signed order kept")

// HeldRetirements is each team with an order to retire a held VM bound,
// in order.
func (w *Worker) HeldRetirements() []teamkey.Key {
	w.mu.Lock()
	defer w.mu.Unlock()
	var teams []teamkey.Key
	for id := range w.state.Retiring {
		teams = append(teams, teamkey.Key(id))
	}
	slices.Sort(teams)
	return teams
}

// FinishHeldVM has this machine end, by itself, the one order to retire a
// held VM that is bound to team: an order it verified, bound with its
// signed envelope before anything moved, and did not end. No order is
// delivered and none is taken: it finishes what began, also after the
// order's own end, and begins nothing.
//
// The envelope that was stored is opened again under the placement keys
// this machine is configured with at now, and must be an order for this
// machine, of the digest, id, team, session, generation and create that
// were stored with it, stored as bound while it was valid and not after
// now, and not yet written down as done. The order's end is not checked
// against now. Everything a delivery counts on must still hold: the
// withdrawal the order names, no link of the team, and the exact record
// under the controller it was bound with. Anything else is refused and
// changes nothing, and the order stays bound.
//
// ready then says whether the machine is fit, as for RetireHeldVM, and
// finish must find the VM proven moved under the order's quarantine and
// end what is left of the move: it begins no move. Its error leaves the
// order bound, whatever it wraps. Only once it answers nil is the record,
// read again, ended and the order written down and unbound, in one write.
// The VM named is returned once the stored order is verified, also with
// an error.
func (w *Worker) FinishHeldVM(ctx context.Context, team teamkey.Key, now time.Time, ready, finish func(context.Context, HeldVM) error) (HeldVM, error) {
	w.policy.Lock()
	defer w.policy.Unlock()
	w.mu.Lock()
	bound, begun := w.state.Retiring[team.String()]
	w.mu.Unlock()
	if !begun || bound.Envelope == "" {
		return HeldVM{}, fmt.Errorf("%w: %s", ErrNotBegun, team)
	}
	o, named, vm, digest, err := w.heldOrder(bound.Envelope, w.cfg.Placement(now))
	if err != nil {
		return HeldVM{}, err
	}
	if named != team || digest != bound.Digest || o.OrderID != bound.OrderID || o.Session != bound.Session ||
		o.Generation != bound.Generation || o.CreateID != bound.CreateID || bound.Controller == "" {
		return HeldVM{}, fmt.Errorf("%w: what is stored of machine order %s for %s is not the order stored with it", ErrConflict, bound.OrderID, team)
	}
	w.mu.Lock()
	_, done := w.state.Orders[o.OrderID]
	switch {
	case now.Before(o.IssuedAt.Add(-signed.ClockTolerance)):
		err = fmt.Errorf("%w: machine order", ErrNotYetValid)
	case bound.BoundAt.Before(o.IssuedAt.Add(-signed.ClockTolerance)) || !bound.BoundAt.Before(o.NotAfter.Time):
		err = fmt.Errorf("%w: machine order %s is not stored as bound while it was valid", ErrConflict, o.OrderID)
	case now.Before(bound.BoundAt.Add(-signed.ClockTolerance)):
		err = fmt.Errorf("%w: machine order %s was bound after now", ErrNotYetValid, o.OrderID)
	case done:
		err = fmt.Errorf("%w: machine order %s is written down as carried out", ErrConflict, o.OrderID)
	default:
		_, err = w.heldAs(o, team, bound.Controller)
	}
	w.mu.Unlock()
	if err != nil {
		return vm, err
	}
	if err = ready(ctx, vm); err == nil {
		err = finish(ctx, vm)
	}
	if err != nil {
		return vm, fmt.Errorf("%w: %w", ErrNotRetired, err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	// Read again: every write of the binding is made with policy held.
	if w.state.Retiring[o.TeamID] != bound {
		return vm, fmt.Errorf("%w: machine order %s", ErrConflict, o.OrderID)
	}
	return vm, w.retired(o, team, digest, bound.Controller)
}

// heldAs is heldVM for a record of controller, the key an order was
// bound with, or of any displaced key where controller is empty.
func (w *Worker) heldAs(o RetireHeldVMOrder, team teamkey.Key, controller string) (int, error) {
	at, err := w.heldVM(o, team)
	if err == nil && controller != "" && w.state.VMs[at].Controller != controller {
		return -1, fmt.Errorf("%w: %s of %s is not the record the order began with", ErrUncertain, o.Session, team)
	}
	return at, err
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
	case !displaced(&w.state, r):
		return -1, fmt.Errorf("%w: %s of %s was reclaimed at epoch %d", ErrCurrentKey, o.Session, team, r.OwnEpoch)
	}
	return at, nil
}
