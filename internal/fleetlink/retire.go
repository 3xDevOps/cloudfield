package fleetlink

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// ActionRetireHeldVM is the action of a RetireHeldVMOrder.
const ActionRetireHeldVM = "retire-held-vm"

// retireAudit is the message of the line this machine's log gets for each
// order to retire a held VM that a placement key signed, whatever became
// of it, and the rest are what became of it: the line's outcome.
const (
	retireAudit     = "fleet order: retire a held VM"
	retireMalformed = "refused: the order is not in its signer's encoding"
	retireOff       = "refused: this machine retires no held VM"
	retireRefused   = "refused: the order is not whole or not for this machine"
	retireWaiting   = "waiting: the reply's documents are not all applied"
	retireRebound   = "refused: the order's id names another signed order"
	retireUntaken   = "refused by this machine's checks"
	retireHanded    = "handed to this machine's checks, which took it"
)

// RetireHeldVMOrder is the machine order by which the operator Actor has
// WorkerID retire the one VM it made for Session of TeamID at Generation
// under CreateID, admitted at AdmissionEpoch, an epoch before Epoch: a VM
// the team's controller at Epoch, CurrentController, cannot reach. The
// serve order numbered WithdrawalSeq at Epoch withdrew the team here.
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

// check is nil for an order that is whole and for workerID in t's cell.
// Whether the order is in its dates, and all it says of the team, the VM
// and the controller, is for Options.RetireHeldVM.
func (o RetireHeldVMOrder) check(t *trust, workerID string) error {
	switch {
	case o.Version != documentVersion:
		return fmt.Errorf("the machine order is version %d and this machine reads %d", o.Version, documentVersion)
	case o.Operator != t.Operator || o.CellID != t.CellID || o.WorkerID != workerID:
		return fmt.Errorf("the machine order is for worker %q in cell %q, not this machine", o.WorkerID, o.CellID)
	case o.OrderID == "" || o.TeamID == "" || o.Session == "" || o.CreateID == "" || o.CurrentController == "" || o.Actor == "" ||
		o.Epoch < 1 || o.WithdrawalSeq < 1 || o.Generation < 1:
		return errors.New("the machine order to retire a held VM names no id, team, session, create, controller, actor, epoch, withdrawal number or generation")
	case o.AdmissionEpoch < 1 || o.AdmissionEpoch >= o.Epoch:
		return fmt.Errorf("the machine order to retire a held VM has admission epoch %d, which is not one before its epoch %d", o.AdmissionEpoch, o.Epoch)
	case !o.IssuedAt.Before(o.NotAfter.Time):
		return errors.New("the machine order to retire a held VM does not end after it was issued")
	}
	return nil
}

// retire takes one order to retire a held VM, the payload of token, which
// a placement key signed. applied says every document of the order's
// reply was applied: the order follows them, as a removal does, and one
// that waits is no error of its own. An order is handed to
// Options.RetireHeldVM only when one is set, the order is whole and for
// this machine, and its id is bound to it; nothing of any other is kept.
// Each one is written to the log with what became of it and, once it is
// read whole, with what it names: never the signed order or a key.
func (w *worker) retire(ctx context.Context, payload []byte, token string, applied bool, bindingErr error, now time.Time) error {
	var o RetireHeldVMOrder
	if err := decode(signed.MachineOrder, payload, &o); err != nil {
		slog.Warn(retireAudit, "outcome", retireMalformed)
		return err
	}
	audit := func(outcome string, err error) {
		attrs := []any{
			"outcome", outcome, "actor", o.Actor, "worker", o.WorkerID, "team", o.TeamID, "session", o.Session,
			"generation", o.Generation, "create", o.CreateID, "order", o.OrderID, "epoch", o.Epoch, "admission_epoch", o.AdmissionEpoch,
		}
		if err != nil {
			attrs = append(attrs, "error", err)
		}
		slog.Warn(retireAudit, attrs...)
	}
	if w.opts.RetireHeldVM == nil {
		audit(retireOff, nil)
		return fmt.Errorf("the machine order asks for %q, which this machine does not do", ActionRetireHeldVM)
	}
	if err := o.check(&w.joined.trust, w.joined.WorkerID); err != nil {
		audit(retireRefused, err)
		return err
	}
	if bindingErr != nil {
		audit(retireRebound, nil)
		return bindingErr
	}
	if !applied {
		audit(retireWaiting, nil)
		return nil
	}
	if err := w.bind(o.OrderID, token); err != nil {
		// The reason names both signed orders by their digests.
		audit(retireRebound, nil)
		return err
	}
	if err := w.hand(ctx, w.opts.RetireHeldVM, fleet.PurposePlacement, signed.MachineOrder, token, now); err != nil {
		audit(retireUntaken, err)
		return err
	}
	audit(retireHanded, nil)
	return nil
}
