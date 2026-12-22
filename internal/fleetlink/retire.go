package fleetlink

import "github.com/3xDevOps/cloudfield/wire/signed"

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
