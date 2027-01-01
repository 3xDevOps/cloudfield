package workerrelease

import (
	"errors"
	"io/fs"
	"os"
)

// OperationRecord returns the canonical name and bytes for an independent
// snapshot. It writes nothing, records no result and never sends a request.
func OperationRecord(op Operation) (string, []byte, error) {
	b, err := operationBytes(op)
	if err != nil {
		return "", nil, err
	}
	return (folder{}).path(op.ID, ".operation"), b, nil
}

// Pending reads the exact operation from a snapshot of the deliveries
// directory. Even an unreadable confirmation prevents treating it as pending.
func Pending(id string, read func(string) ([]byte, error)) (Operation, error) {
	var d folder
	b, err := read(d.path(id, ".operation"))
	if err != nil {
		return Operation{}, err
	}
	op, err := operationOf(b)
	if err != nil {
		return Operation{}, err
	}
	if op.ID != id {
		return Operation{}, errors.New("workerrelease: another operation is stored under this id")
	}
	if _, err := read(d.path(id, ".confirmation")); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return Operation{}, err
		}
		return Operation{}, errors.New("workerrelease: a confirmation is already stored")
	}
	return op, nil
}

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
