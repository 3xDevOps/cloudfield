package workerrelease

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

const (
	decisionDomain = "cloudfield/workerrelease/decision/v1\x00"
	removalDomain  = "cloudfield/workerrelease/removal/v1\x00"
)

// Removals keeps, on a worker, each operation the worker decided to carry
// out and each one it carried out, one pair of files per operation id.
// They are the worker's own records: a controller's Deliveries holds none
// of them and reads none of them.
//
// One process at a time opens a directory.
//
// A decision is kept before anything is removed and names the one sandbox
// it was made for. Neither record permits removing anything else, and
// neither says anything of a sandbox that appears later under the same
// names.
type Removals struct{ folder }

// OpenRemovals opens the records in dir, which it creates and syncs with
// every directory above it.
func OpenRemovals(dir string) (*Removals, error) {
	f, err := openFolder(dir, syncDir)
	if err != nil {
		return nil, err
	}
	return &Removals{f}, nil
}

// Decide keeps that the worker will carry op out on the sandbox it holds
// as instance. It returns nil once that is on disk, and again for the
// same operation and instance. Another operation or another instance
// under op's id is an error.
func (r *Removals) Decide(op Operation, instance string) error {
	intent, err := operationBytes(op)
	if err == nil && instance == "" {
		err = errors.New("the sandbox has no name of its own")
	}
	if err == nil {
		err = r.keep(r.path(op.ID, ".decision"), decision(instance, intent))
	}
	if err != nil {
		return fmt.Errorf("workerrelease: keep the decision: %w", err)
	}
	return nil
}

// Decided returns the instance Decide kept with op, and false where no
// decision is kept under op's id. A decision kept for an operation that
// differs from op in any field is an error.
func (r *Removals) Decided(op Operation) (instance string, found bool, err error) {
	intent, err := operationBytes(op)
	if err != nil {
		return "", false, err
	}
	b, err := os.ReadFile(r.path(op.ID, ".decision"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("workerrelease: read the decision: %w", err)
	}
	p := parser{b: bytes.TrimPrefix(b, []byte(decisionDomain))}
	instance = p.str()
	if instance == "" || !bytes.Equal(b, decision(instance, intent)) {
		return "", false, errors.New("workerrelease: another decision is stored under this id")
	}
	return instance, true, nil
}

// Removed keeps that op was carried out and returns the confirmation that
// answers it. The caller has seen the sandbox of op's decision gone. An
// operation with no decision kept is an error.
func (r *Removals) Removed(op Operation) (Confirmation, error) {
	want, result, err := removal(op)
	if err == nil {
		var found bool
		if _, found, err = r.Decided(op); err == nil && !found {
			err = errors.New("no decision is stored")
		}
	}
	if err == nil {
		err = r.keep(r.path(op.ID, ".removal"), result)
	}
	if err != nil {
		return Confirmation{}, fmt.Errorf("workerrelease: keep the removal: %w", err)
	}
	return want, nil
}

// Confirmed returns the confirmation Removed kept for op, and false where
// op's decision or removal is not kept. A record kept under op's id for
// another operation is an error.
func (r *Removals) Confirmed(op Operation) (Confirmation, bool, error) {
	want, result, err := removal(op)
	if err != nil {
		return Confirmation{}, false, err
	}
	_, found, err := r.Decided(op)
	if err == nil && found {
		found, err = holds(r.path(op.ID, ".removal"), result)
	}
	if err == nil && found {
		err = r.flush(r.dir)
	}
	if err != nil || !found {
		return Confirmation{}, false, err
	}
	return want, true, nil
}

// decision is the bytes kept for a decision to carry out the operation
// of intent on instance.
func decision(instance string, intent []byte) []byte {
	w := binder{b: []byte(decisionDomain)}
	w.str(instance)
	return append(w.b, intent...)
}

// removal is records for a worker: the confirmation that answers op and
// the bytes kept once op was carried out.
func removal(op Operation) (want Confirmation, result []byte, err error) {
	want, _, _, err = records(op)
	if err != nil {
		return Confirmation{}, nil, err
	}
	w := binder{b: []byte(removalDomain)}
	w.str(want.ID)
	w.digest(want.OperationDigest)
	return want, w.b, nil
}
