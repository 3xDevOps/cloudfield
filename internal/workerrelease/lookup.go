package workerrelease

import (
	"errors"
	"os"
)

// Delivered returns the operation kept under id and the confirmation
// stored for it, both read from the directory now. It sends nothing and
// keeps nothing: an operation still waiting for its answer stays waiting,
// and only Deliver or Resume asks its worker again.
//
// Every error is ErrUnconfirmed. One for an id nothing was kept under
// wraps fs.ErrNotExist.
func (d *Deliveries) Delivered(id string) (Operation, Confirmation, error) {
	var op Operation
	b, err := os.ReadFile(d.path(id, ".operation"))
	if err == nil {
		op, err = operationOf(b)
	}
	if err == nil && op.ID != id {
		err = errors.New("another record is stored under this id")
	}
	if err != nil {
		return Operation{}, Confirmation{}, unconfirmed("read the stored operation", err)
	}
	confirmation, err := d.Confirmed(op)
	if err != nil {
		return Operation{}, Confirmation{}, err
	}
	return op, confirmation, nil
}
