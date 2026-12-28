package workercheck

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// heldRow is run-1 of the held world as Held reads it there.
func heldRow(session string, generation int64) Held {
	return Held{
		Team: heldTeam, Session: session, Generation: generation, CreateID: "create0000000001", AdmissionEpoch: 1,
		PriorController: firstController, Epoch: 2, WithdrawalSeq: 3, CurrentController: currentController,
	}
}

// otherRow is the other team's run-1: displaced, with no withdrawal held
// and no link ever checked.
var otherRow = Held{Team: otherTeam, Session: "run-1", Generation: 2, CreateID: "create0000000001", AdmissionEpoch: 1, PriorController: firstController}

func wantHeld(t *testing.T, w *Worker, what string, want ...Held) {
	t.Helper()
	if got := w.Held(); !slices.Equal(got, want) {
		t.Fatalf("%s: held\n%+v\nwant\n%+v", what, got, want)
	}
}

// Held lists every displaced record, of every team, with exactly what
// the order that retires one names, and no record of the current key.
func TestHeldReadsWhatAnOrderToRetireCountsOn(t *testing.T) {
	h := newHeldWorld(t, nil)
	before := h.stored()
	wantHeld(t, h.w, "the held world", heldRow("run-1", 2), heldRow("run-2", 1), otherRow)
	if !bytes.Equal(before, h.stored()) {
		t.Fatal("reading the held records wrote the worker's state")
	}
	row := h.w.Held()[0]
	envelope := h.order(func(o *RetireHeldVMOrder) {
		o.Epoch, o.WithdrawalSeq, o.Session, o.Generation = row.Epoch, row.WithdrawalSeq, row.Session, row.Generation
		o.CreateID, o.AdmissionEpoch, o.CurrentController = row.CreateID, row.AdmissionEpoch, row.CurrentController
	})
	if _, err := h.retire(envelope); err != nil {
		t.Fatalf("an order of what Held read: %v", err)
	}
	wantHeld(t, h.w, "once run-1 is retired", heldRow("run-2", 1), otherRow)
}

// What the worker does not have is left empty, and nothing stands in for
// it: each change is one the order's own check refuses.
func TestHeldLeavesOutWhatTheWorkerDoesNotHave(t *testing.T) {
	behind := t0.Add(-time.Hour).UTC()
	for what, c := range map[string]struct {
		edit func(*State)
		want func(*Held)
	}{
		"the serve order held is an assignment": {
			func(s *State) { o := s.Serve[heldTeam]; o.Action = ActionAssign; s.Serve[heldTeam] = o },
			func(h *Held) { h.Epoch, h.WithdrawalSeq = 0, 0 },
		},
		"the withdrawal is of an earlier epoch": {
			func(s *State) { o := s.Serve[heldTeam]; o.Epoch = 1; s.Serve[heldTeam] = o },
			func(h *Held) { h.Epoch, h.WithdrawalSeq = 0, 0 },
		},
		"the team was removed": {
			func(s *State) { s.Removed = map[string]string{heldTeam: "remove-1"} },
			func(h *Held) { h.Epoch, h.WithdrawalSeq = 0, 0 },
		},
		"no link was checked at the team's epoch": {
			func(s *State) { s.Inventory.Linked[heldTeam] = LinkSeen{Controller: currentController, Epoch: 1} },
			func(h *Held) { h.CurrentController = "" },
		},
		"no journal is kept": {
			func(s *State) { s.Inventory = nil },
			func(h *Held) { h.CurrentController = "" },
		},
		"the record's grant is not its create": {
			func(s *State) { s.VMs[0].Grant = "grant-1" },
			func(h *Held) { h.CreateID = "" },
		},
		"the time it fell behind was kept": {
			func(s *State) { s.VMs[0].BehindAt = behind },
			func(h *Held) { h.Since = behind },
		},
	} {
		t.Run(what, func(t *testing.T) {
			h := newHeldWorld(t, c.edit)
			want := heldRow("run-1", 2)
			c.want(&want)
			got := h.w.Held()[0]
			// The time was stored and read back: it is the same instant.
			if got.Since.Equal(want.Since) {
				got.Since = want.Since
			}
			if got != want {
				t.Fatalf("held\n%+v\nwant\n%+v", got, want)
			}
			if !want.Since.IsZero() {
				return
			}
			if _, err := h.retire(h.order(nil)); err == nil {
				t.Fatal("the order was carried out over what Held left empty")
			}
		})
	}
}

// A rise of the team's epoch, and the link that brings it, change which
// records are held and what is known of them.
func TestHeldFollowsTheTeamsEpochAndItsLinks(t *testing.T) {
	h := newHeldWorld(t, nil)
	certificate := func(controller string, epoch int64) string {
		return checktest.Sign(h.s.identity, signed.TeamCertificate, TeamCertificate{
			Version: 1, Operator: "o", CellID: "c", TeamID: heldTeam, Epoch: epoch, PublicKey: controller,
			IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
		})
	}
	current, _, err := h.w.OpenLink(certificate(currentController, 2), bytes.Repeat([]byte{2}, ed25519.PublicKeySize), t0)
	if err != nil {
		t.Fatal(err)
	}
	linked := func(session string, generation int64) Held {
		row := heldRow(session, generation)
		row.Linked = true
		return row
	}
	wantHeld(t, h.w, "with a link of the current key open", linked("run-1", 2), linked("run-2", 1), otherRow)
	h.w.CloseLink(current)
	wantHeld(t, h.w, "with that link closed", heldRow("run-1", 2), heldRow("run-2", 1), otherRow)

	// The first key comes back at epoch 3: its records are its own again,
	// and the record of the key that was current is the one displaced.
	if _, _, err = h.w.OpenLink(certificate(firstController, 3), bytes.Repeat([]byte{1}, ed25519.PublicKeySize), t0); err != nil {
		t.Fatal(err)
	}
	wantHeld(t, h.w, "once the epoch rose", Held{
		Team: heldTeam, Session: "run-3", Generation: 1, CreateID: "create0000000001", AdmissionEpoch: 2, PriorController: currentController,
		Since: t0.UTC(), CurrentController: firstController, Linked: true,
	}, otherRow)
}

// failingSlice is a slice whose freeze is never confirmed.
type failingSlice struct{ fakeSlice }

func (*failingSlice) Freeze(context.Context, teamkey.Key) error {
	return errors.New("the slice does not read frozen")
}

func TestFrozenReadTellsUnknownFromNotFrozen(t *testing.T) {
	const team, unconfirmed, never = teamkey.Key(heldTeam), teamkey.Key(otherTeam), teamkey.Key("tzzzzzzzzzzzz")
	want := func(f *Fence, team teamkey.Key, what string, frozen, known bool) {
		t.Helper()
		if gotFrozen, gotKnown := f.FrozenRead(team); gotFrozen != frozen || gotKnown != known {
			t.Fatalf("%s: frozen %v known %v, want %v %v", what, gotFrozen, gotKnown, frozen, known)
		}
		if f.Frozen(team) != frozen {
			t.Fatalf("%s: Frozen is %v", what, !frozen)
		}
	}
	f, err := NewFence(DefaultFenceTimes, &fakeSlice{}, &fakeTaps{})
	if err != nil {
		t.Fatal(err)
	}
	want(f, never, "a team the fence never watched", false, false)
	f.Watch(team, t0)
	want(f, team, "a watched team that runs", false, true)
	done, err := f.Begin(team)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Tick(context.Background(), t0.Add(DefaultFenceTimes.PlannedGap)); err != nil {
		t.Fatal(err)
	}
	want(f, team, "a held team whose freeze waits for an operation", false, false)
	done()
	if err = f.Tick(context.Background(), t0.Add(DefaultFenceTimes.PlannedGap)); err != nil {
		t.Fatal(err)
	}
	want(f, team, "a held team whose freeze is confirmed", true, true)

	f, err = NewFence(DefaultFenceTimes, &failingSlice{}, &fakeTaps{})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Recover(context.Background(), []teamkey.Key{unconfirmed}, t0); err == nil {
		t.Fatal("a freeze that was not confirmed was not reported")
	}
	want(f, unconfirmed, "a held team whose freeze was not confirmed", false, false)
}
