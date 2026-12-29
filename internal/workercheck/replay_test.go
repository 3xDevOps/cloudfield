package workercheck

import (
	"context"
	"crypto/ed25519"
	"errors"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// second is another identity key in force, and takes an order signed with
// either key.
func (d *dialer) second() (key ed25519.PrivateKey, take func(envelope string) error) {
	key = seeded(9)
	keys := append(d.identity(), key.Public().(ed25519.PublicKey))
	return key, func(envelope string) error {
		return d.w.ApplyAssignment(context.Background(), "o", "c", string(signed.ServeOrder), envelope, keys, t0)
	}
}

// unchanged runs take, which must return want, and checks it left the
// stored state and the targets as they were.
func (d *dialer) unchanged(what string, want error, take func() error) {
	d.t.Helper()
	stored, targets := d.stored(), d.w.DialTargets()
	if err := take(); !errors.Is(err, want) {
		d.t.Errorf("%s: %v, want %v", what, err, want)
	}
	if got := d.stored(); got != stored {
		d.t.Errorf("%s: stored state changed from\n%s\nto\n%s", what, stored, got)
	}
	wantTargets(d.t, d.w, what, targets...)
}

// storedRef is the reference the store holds for a's order.
func (d *dialer) storedRef() string {
	d.t.Helper()
	state, err := d.store.Load()
	if err != nil {
		d.t.Fatal(err)
	}
	return state.ServeRefs[dialA]
}

func TestWithdrawalUnderAnotherSignatureIsNoReplay(t *testing.T) {
	d := newDialer(t, FileStore{Path: filepath.Join(t.TempDir(), "worker.json")})
	other, take := d.second()
	resign := func(action, address string, seq int64) string {
		return checktest.Sign(other, signed.ServeOrder, ServeOrder{
			Version: 1, Operator: "o", CellID: "c", WorkerID: "w", TeamID: dialA, Epoch: 1, Action: action, Address: address, Seq: seq, IssuedAt: signed.At(t0),
		})
	}
	a := d.assign(dialA, "a.example.test:443", 1, 1)
	l := d.open(a)
	d.resident(l)

	// An assignment signed again is the assignment held, under the
	// reference it was first stored with.
	d.unchanged("the assignment under the other key", nil, func() error { return take(resign(ActionAssign, a.Address, 1)) })

	first := d.order(dialA, ActionWithdraw, "", 1, 2)
	wa := d.withdrawn(a, 1, 2)
	if got := d.storedRef(); got != Reference(first) || resign(ActionWithdraw, "", 2) == first {
		t.Fatalf("stored reference %s, want that of the withdrawal taken", got)
	}
	wantTargets(t, d.w, "withdrawn", wa)
	for _, when := range []string{"", ", after a restart"} {
		d.unchanged("the withdrawal under the other key"+when, ErrConflict, func() error { return take(resign(ActionWithdraw, "", 2)) })
		d.unchanged("the withdrawal again"+when, nil, func() error { return take(first) })
		d.restart()
	}
	l = d.open(wa)

	// A higher number is a new order whichever key signed it, and is
	// stored with its own reference.
	next := resign(ActionWithdraw, "", 3)
	if err := take(next); err != nil {
		t.Fatal(err)
	}
	if got := d.storedRef(); got != Reference(next) {
		t.Errorf("stored reference %s, want that of the new withdrawal", got)
	}
	wa.Seq, wa.Ref = 3, Reference(next)
	wantTargets(t, d.w, "withdrawn under a new number", wa)
	if !d.w.Current(l) {
		t.Error("a withdrawal at the same epoch closed the link")
	}
	d.unchanged("the new withdrawal under the first key", ErrConflict, func() error { return d.take(d.order(dialA, ActionWithdraw, "", 1, 3)) })
	d.unchanged("the new withdrawal again", nil, func() error { return take(next) })

	if err := d.w.Destroy(l, "s", 1); err != nil {
		t.Fatal(err)
	}
	d.remove(dialA, 1, 3)
	d.unchanged("the withdrawal again, after the removal", nil, func() error { return take(next) })
	d.unchanged("the withdrawal under the first key, after the removal", ErrConflict, func() error {
		return d.take(d.order(dialA, ActionWithdraw, "", 1, 3))
	})
}

// A withdrawal stored without its reference is not answered as a replay,
// and no reference is made up for it from what arrives later.
func TestWithdrawalReplayNeedsTheStoredReference(t *testing.T) {
	d := newDialer(t, FileStore{Path: filepath.Join(t.TempDir(), "worker.json")})
	d.assign(dialA, "a.example.test:443", 1, 1)
	withdrawal := d.order(dialA, ActionWithdraw, "", 1, 2)
	if err := d.take(withdrawal); err != nil {
		t.Fatal(err)
	}
	d.w.mu.Lock()
	err := d.w.update(func(s *State) { delete(s.ServeRefs, dialA) })
	d.w.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for _, when := range []string{"", ", after a restart"} {
		d.restart()
		d.unchanged("the withdrawal again"+when, ErrNoReference, func() error { return d.take(withdrawal) })
		if got := d.storedRef(); got != "" {
			t.Fatalf("a reference was made up%s: %s", when, got)
		}
	}

	next := d.order(dialA, ActionWithdraw, "", 1, 3)
	if err := d.take(next); err != nil {
		t.Fatal(err)
	}
	if got := d.storedRef(); got != Reference(next) {
		t.Errorf("stored reference %s, want that of the new withdrawal", got)
	}
	d.restart()
	d.unchanged("the new withdrawal again", nil, func() error { return d.take(next) })
	d.unchanged("the earlier withdrawal", ErrStale, func() error { return d.take(withdrawal) })
}
