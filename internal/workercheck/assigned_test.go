package workercheck

import (
	"context"
	"crypto/ed25519"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func (s signers) order(w *Worker, team, action string, seq int64) error {
	o := ServeOrder{
		Version: 1, Operator: "o", CellID: "c", WorkerID: "w", TeamID: team, Epoch: 1, Action: action, Seq: seq, IssuedAt: signed.At(t0),
	}
	if action == ActionAssign {
		o.Address = "a:1"
	}
	return w.ApplyAssignment(context.Background(), "o", "c", string(signed.ServeOrder), checktest.Sign(s.identity, signed.ServeOrder, o),
		[]ed25519.PublicKey{s.identity.Public().(ed25519.PublicKey)}, t0)
}

func assigned(t *testing.T, w *Worker, what string, want ...teamkey.Key) {
	t.Helper()
	if got := w.AssignedTeams(); !slices.Equal(got, want) {
		t.Errorf("%s: assigned teams %v, want %v", what, got, want)
	}
}

func TestAssignedTeams(t *testing.T) {
	const a, b, c = "taaaaaaaaaaaa", "tbbbbbbbbbbbb", "tcccccccccccc"
	store := FileStore{Path: filepath.Join(t.TempDir(), "worker.json")}
	s := keys(t)
	w := reopen(t, store, s)
	if got := w.AssignedTeams(); got == nil || len(got) != 0 {
		t.Errorf("with no order taken: %#v", got)
	}

	// No team here has a VM: a team is assigned by its order alone.
	for _, team := range []string{c, a, b} {
		if err := s.order(w, team, ActionAssign, 1); err != nil {
			t.Fatal(err)
		}
	}
	assigned(t, w, "three orders taken out of order", a, b, c)
	if len(w.Teams()) != 0 {
		t.Errorf("teams with a VM: %v", w.Teams())
	}

	got := w.AssignedTeams()
	got[0] = "tzzzzzzzzzzzz"
	_ = append(got[:1], "tyyyyyyyyyyyy")
	assigned(t, w, "after the caller wrote to its copy", a, b, c)

	if err := s.order(w, b, ActionWithdraw, 2); err != nil {
		t.Fatal(err)
	}
	assigned(t, w, "b withdrawn", a, c)
	if err := s.order(w, b, ActionAssign, 1); !errors.Is(err, ErrStale) {
		t.Fatalf("the older assignment of b: %v", err)
	}
	assigned(t, w, "b's older assignment refused", a, c)

	_, other, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	forged := checktest.Sign(other, signed.ServeOrder, ServeOrder{
		Version: 1, Operator: "o", CellID: "c", WorkerID: "w", TeamID: b, Epoch: 1, Action: ActionAssign, Address: "a:1", Seq: 3, IssuedAt: signed.At(t0),
	})
	if err := w.ApplyAssignment(context.Background(), "o", "c", string(signed.ServeOrder), forged,
		[]ed25519.PublicKey{s.identity.Public().(ed25519.PublicKey)}, t0); err == nil {
		t.Fatal("an order under another key was taken")
	}
	assigned(t, w, "an order under another key", a, c)

	remove := checktest.Sign(s.placement, signed.MachineOrder, RemoveTeamOrder{
		Version: 1, Operator: "o", CellID: "c", WorkerID: "w", OrderID: "remove-1", Action: ActionRemoveTeam, TeamID: b, Epoch: 1, WithdrawalSeq: 2,
		IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
	})
	if err := w.RemoveTeam(context.Background(), "o", "c", string(signed.MachineOrder), remove,
		[]ed25519.PublicKey{s.placement.Public().(ed25519.PublicKey)}, t0); err != nil {
		t.Fatal(err)
	}
	assigned(t, w, "b removed", a, c)

	w = reopen(t, store, s)
	assigned(t, w, "after a restart", a, c)
	if err := s.order(w, a, ActionAssign, 1); err != nil {
		t.Fatalf("a's order again: %v", err)
	}
	assigned(t, w, "a's order again", a, c)
	if err := s.order(w, b, ActionAssign, 3); err != nil {
		t.Fatal(err)
	}
	assigned(t, w, "b assigned anew", a, b, c)
}

// An assignment that is not stored is not held.
func TestAssignedTeamsNeedTheStore(t *testing.T) {
	store := &failingStore{fail: true}
	s := keys(t)
	w := reopen(t, store, s)
	if err := s.order(w, "taaaaaaaaaaaa", ActionAssign, 1); err == nil {
		t.Fatal("an order was taken without being stored")
	}
	assigned(t, w, "an order that was not stored")
	store.fail = false
	if err := s.order(w, "taaaaaaaaaaaa", ActionAssign, 1); err != nil {
		t.Fatal(err)
	}
	store.fail = true
	if err := s.order(w, "taaaaaaaaaaaa", ActionWithdraw, 2); err == nil {
		t.Fatal("a withdrawal was taken without being stored")
	}
	assigned(t, w, "a withdrawal that was not stored", "taaaaaaaaaaaa")
}
