package workerrelease

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Each digest hashes its domain, then every field in declaration order:
// a string as its length and bytes, a number as eight big-endian bytes,
// a flag as one byte, a digest as it is, a time as its Unix seconds and
// nanoseconds, a list as its count and elements. A change to a bound
// type or to this layout takes a new version in both domains.
const (
	operationDomain = "cloudfield/workerrelease/operation/v1\x00"
	inventoryDomain = "cloudfield/workerrelease/inventory/v1\x00"
)

// Operation is one request to remove one stopped sandbox, as the
// controller sends it and the worker answers it.
type Operation struct {
	// ID tells this operation from every other. The controller chooses
	// it once and repeats it on every retry.
	ID string
	// Epoch is the controller epoch of the authenticated link the
	// operation is sent on. Request.Admission.Epoch is the epoch the
	// sandbox was first admitted under and is not this one.
	Epoch int64
	// Wake is the wake number the inventory holds for the generation.
	Wake uint64
	// InventoryDigest is InventoryDigest of the inventory the receipts
	// in Request were made for.
	InventoryDigest artifact.Digest
	Request         Request
}

// Confirmation is the worker's answer that it carried out the operation
// with this id and this digest. It says nothing of any other operation.
type Confirmation struct {
	ID              string
	OperationDigest artifact.Digest
}

// OperationDigest binds every field of op: the id, the link's epoch, the
// wake, the inventory digest and the whole request, with its admission
// and each receipt in order. Two operations have one digest only when
// every field is equal, a time compared as an instant.
//
// The digest names an operation. It proves nothing about who made it and
// permits nothing: the worker still checks the request with Verify.
func OperationDigest(op Operation) (artifact.Digest, error) {
	b, err := operationBytes(op)
	if err != nil {
		return artifact.Digest{}, err
	}
	return artifact.Digest(sha256.Sum256(b)), nil
}

// InventoryDigest binds every field of inv, the checkouts in order. It
// names an inventory and permits nothing.
func InventoryDigest(inv Inventory) (artifact.Digest, error) {
	if inv.Worker == "" {
		return artifact.Digest{}, errors.New("workerrelease: the inventory names no worker")
	}
	w := binder{b: []byte(inventoryDomain)}
	w.str(inv.Worker)
	w.flag(inv.Booted)
	w.flag(inv.Stopped)
	w.u64(inv.Wake)
	w.digest(inv.Disk)
	w.u64(uint64(len(inv.Checkouts)))
	for _, c := range inv.Checkouts {
		w.run(c)
	}
	return artifact.Digest(sha256.Sum256(w.b)), nil
}

// operationBytes returns what OperationDigest hashes.
func operationBytes(op Operation) ([]byte, error) {
	if op.ID == "" || op.Epoch < 1 || op.Wake == 0 || op.InventoryDigest == (artifact.Digest{}) {
		return nil, errors.New("workerrelease: the operation is incomplete")
	}
	w := binder{b: []byte(operationDomain)}
	w.str(op.ID)
	w.i64(op.Epoch)
	w.u64(op.Wake)
	w.digest(op.InventoryDigest)

	r := op.Request
	w.str(r.Worker)
	w.str(r.Team)
	w.str(r.Controller)
	w.str(r.CreateID)
	w.run(r.Run)
	w.i64(r.Generation)

	a := r.Admission
	w.str(a.Under)
	w.str(a.GrantID)
	w.str(a.LeaseID)
	w.i64(a.Epoch)
	w.i64(a.Seq)
	w.str(a.CreateID)
	w.time(a.CreatedAt.Time)

	w.u64(uint64(len(r.Receipts)))
	for _, c := range r.Receipts {
		w.run(c.Run)
		w.i64(c.Generation)
		w.u64(c.Wake)
		w.run(c.Checkout)
		w.str(c.Kind)
		w.digest(c.Manifest)
		w.i64(c.Size)
		w.time(c.At)
		w.flag(c.Clean)
		w.digest(c.Disk)
	}
	return w.b, nil
}

type binder struct{ b []byte }

func (w *binder) u64(v uint64) { w.b = binary.BigEndian.AppendUint64(w.b, v) }

func (w *binder) i64(v int64) { w.u64(uint64(v)) }

func (w *binder) str(s string) {
	w.u64(uint64(len(s)))
	w.b = append(w.b, s...)
}

func (w *binder) run(id domain.RunID) { w.str(string(id)) }

func (w *binder) digest(d artifact.Digest) { w.b = append(w.b, d[:]...) }

func (w *binder) flag(v bool) {
	if v {
		w.b = append(w.b, 1)
		return
	}
	w.b = append(w.b, 0)
}

func (w *binder) time(t time.Time) {
	w.i64(t.Unix())
	w.i64(int64(t.Nanosecond()))
}

// operationOf reads the operation operationBytes wrote as b. Bytes that
// operationBytes would not write for what they read as are an error.
func operationOf(b []byte) (Operation, error) {
	rest, ok := bytes.CutPrefix(b, []byte(operationDomain))
	p := parser{b: rest, bad: !ok}
	op := Operation{ID: p.str(), Epoch: p.i64(), Wake: p.u64(), InventoryDigest: p.digest()}

	r := &op.Request
	r.Worker, r.Team, r.Controller, r.CreateID = p.str(), p.str(), p.str(), p.str()
	r.Run, r.Generation = domain.RunID(p.str()), p.i64()

	a := &r.Admission
	a.Under, a.GrantID, a.LeaseID = p.str(), p.str(), p.str()
	a.Epoch, a.Seq, a.CreateID = p.i64(), p.i64(), p.str()
	a.CreatedAt.Time = p.time()

	// Each receipt is longer than a byte, so a count the bytes cannot hold
	// reserves nothing.
	for n := p.u64(); n > 0 && !p.bad; n-- {
		c := artifact.Receipt{Run: domain.RunID(p.str()), Generation: p.i64(), Wake: p.u64(), Checkout: domain.RunID(p.str()), Kind: p.str()}
		c.Manifest, c.Size, c.At, c.Clean, c.Disk = p.digest(), p.i64(), p.time(), p.flag(), p.digest()
		r.Receipts = append(r.Receipts, c)
	}
	if again, err := operationBytes(op); p.bad || len(p.b) != 0 || err != nil || !bytes.Equal(again, b) {
		return Operation{}, errors.New("workerrelease: the stored operation cannot be read")
	}
	return op, nil
}

// parser reads what a binder wrote. bad is set once the bytes ran out,
// and every read after that is zero.
type parser struct {
	b   []byte
	bad bool
}

func (p *parser) take(n uint64) []byte {
	if p.bad || n > uint64(len(p.b)) {
		p.bad = true
		return nil
	}
	out := p.b[:n]
	p.b = p.b[n:]
	return out
}

func (p *parser) u64() uint64 {
	b := p.take(8)
	if b == nil {
		return 0
	}
	return binary.BigEndian.Uint64(b)
}

func (p *parser) i64() int64 { return int64(p.u64()) }

func (p *parser) str() string { return string(p.take(p.u64())) }

func (p *parser) digest() (d artifact.Digest) {
	copy(d[:], p.take(uint64(len(d))))
	return d
}

func (p *parser) flag() bool {
	b := p.take(1)
	return len(b) == 1 && b[0] == 1
}

func (p *parser) time() time.Time {
	sec, nsec := p.i64(), p.i64()
	return time.Unix(sec, nsec).UTC()
}
