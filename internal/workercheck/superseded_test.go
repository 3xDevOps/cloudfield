package workercheck

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

const behindTeam = "taaaaaaaaaaaa"

// otherKey is the host key of a second controller of the test team.
func otherKey() []byte {
	key := make([]byte, ed25519.PublicKeySize)
	key[0] = 1
	return key
}

// linkAs opens a link of the test team at now for the controller whose
// host key is key, at epoch.
func (s signers) linkAs(w *Worker, key []byte, epoch int64, now time.Time) (*Link, error) {
	cert := checktest.Sign(s.identity, signed.TeamCertificate, TeamCertificate{
		Version: 1, Operator: "o", CellID: "c", TeamID: behindTeam, Epoch: epoch, PublicKey: base64.RawURLEncoding.EncodeToString(key),
		IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
	})
	l, _, err := w.OpenLink(cert, key, now)
	return l, err
}

// grantAs is a grant numbered n for generation of session, to the
// controller whose host key is key, at epoch.
func (s signers) grantAs(t *testing.T, n int, key []byte, epoch int64, session string, generation int64) string {
	t.Helper()
	doc, err := placementv1.Sign(s.placement, placementv1.Grant{
		Version: 1, Cell: "c", Worker: "w", Team: behindTeam, Controller: base64.RawURLEncoding.EncodeToString(key), Epoch: epoch,
		Session: session, Kind: "session", Generation: generation,
		Shape: Shape{CPUMillis: 1, MemoryBytes: 1}, EndBy: signed.At(t0.Add(time.Hour)),
		GrantID: fmt.Sprintf("grant%011d", n), IssuedAt: signed.At(t0), CreateBy: signed.At(t0.Add(time.Minute)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// twoMade is a worker that serves the test team, whose first controller
// made s1 and s2 at epoch 1, with that controller's link and the store.
func twoMade(t *testing.T) (signers, *failingStore, *Worker, *Link) {
	t.Helper()
	store := &failingStore{}
	s := keys(t)
	w := reopen(t, store, s)
	s.serve(t, w)
	l := s.link(t, w)
	for n, session := range []string{"s1", "s2"} {
		if _, err := w.Create(l, s.grant(t, n+1, session), ask(session), t0); err != nil {
			t.Fatal(err)
		}
	}
	if behind := w.Behind(); len(behind) != 0 {
		t.Fatalf("at the team's own epoch the machine reads %+v as behind", behind)
	}
	return s, store, w, l
}

// wantCounted fails unless w counts exactly sessions, each at generation
// 1, as the test team's.
func wantCounted(t *testing.T, what string, w *Worker, sessions ...string) {
	t.Helper()
	held := w.Residents()
	if len(held) != len(sessions) {
		t.Fatalf("%s the machine counts %+v; want %q", what, held, sessions)
	}
	for i, session := range sessions {
		if held[i].Team != behindTeam || held[i].Session != session {
			t.Fatalf("%s the machine counts %+v; want %q", what, held, sessions)
		}
	}
}

// wantBehind fails unless w reads exactly sessions as behind, admitted at
// epoch 1 with the team now at epoch, since since, and linked or not.
func wantBehind(t *testing.T, what string, w *Worker, epoch int64, since time.Time, linked bool, sessions ...string) {
	t.Helper()
	behind := w.Behind()
	if len(behind) != len(sessions) {
		t.Fatalf("%s the machine reads %+v as behind; want %q", what, behind, sessions)
	}
	for i, session := range sessions {
		want := Behind{Worker: "w", Team: behindTeam, Session: session, Generation: 1, Epoch: 1, TeamEpoch: epoch, Since: since, Linked: linked}
		if got := behind[i]; got.Since.Equal(want.Since) {
			got.Since = want.Since
			if got == want {
				continue
			}
		}
		t.Fatalf("%s the machine reads %+v as behind; want %+v", what, behind[i], want)
	}
}

// The VMs a team's controller made stay in the machine's own count of
// itself once the team has another controller key at a later epoch, and
// are read as behind since that link opened. The new controller is
// answered nothing of them and removes none, the earlier one gets no link
// again, and neither a later epoch nor a restart moves the time or the
// count.
func TestAnEarlierControllersVMsStayCounted(t *testing.T) {
	s, store, w, earlier := twoMade(t)
	raised := t0.Add(time.Minute)
	later, err := s.linkAs(w, otherKey(), 2, raised)
	if err != nil {
		t.Fatal(err)
	}
	if own, listErr := w.List(later); listErr != nil || len(own) != 0 {
		t.Fatalf("the new controller is listed %+v, %v; want nothing of the earlier one's", own, listErr)
	}
	if _, err = w.VM(later, "s1"); !errors.Is(err, ErrNoSuchSession) {
		t.Fatalf("the new controller's read of the earlier one's VM = %v", err)
	}
	if err = w.Destroy(later, "s1", 1); !errors.Is(err, ErrNoSuchSession) {
		t.Fatalf("the new controller's removal of the earlier one's VM = %v", err)
	}
	if err = w.Destroy(earlier, "s1", 1); !errors.Is(err, ErrLinkClosed) {
		t.Fatalf("a removal on the earlier controller's link, below the team's epoch = %v", err)
	}
	if _, err = s.linkAs(w, make([]byte, ed25519.PublicKeySize), 1, raised); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("the earlier controller's link at its own epoch = %v", err)
	}
	wantCounted(t, "after the key changed", w, "s1", "s2")
	wantBehind(t, "after the key changed", w, 2, raised, false, "s1", "s2")

	// A grant of the earlier epoch admits nothing, and the new
	// controller's own VM is counted beside the two and is not behind.
	if _, err = w.Create(later, s.grantAs(t, 10, otherKey(), 1, "s3", 1), ask("s3"), t0); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("a create under a grant of the earlier epoch = %v", err)
	}
	if _, err = w.Create(later, s.grantAs(t, 11, otherKey(), 2, "s3", 1), ask("s3"), t0); err != nil {
		t.Fatal(err)
	}
	wantCounted(t, "after the new controller's create", w, "s1", "s2", "s3")
	wantBehind(t, "after the new controller's create", w, 2, raised, false, "s1", "s2")

	// A later epoch leaves the time as it was first kept. The VM made at
	// epoch 2 falls behind then.
	again := raised.Add(time.Minute)
	if _, err = s.linkAs(w, otherKey(), 3, again); err != nil {
		t.Fatal(err)
	}
	for _, read := range []*Worker{w, reopen(t, store, s)} {
		wantCounted(t, "after a second rise", read, "s1", "s2", "s3")
		behind := read.Behind()
		if len(behind) != 3 || !behind[0].Since.Equal(raised) || !behind[1].Since.Equal(raised) || behind[0].TeamEpoch != 3 ||
			behind[2].Session != "s3" || behind[2].Epoch != 2 || !behind[2].Since.Equal(again) {
			t.Fatalf("after a second rise the machine reads %+v as behind", behind)
		}
	}
}

// A controller that keeps its key across a rise of the team's epoch still
// reads and removes what it made before: its VMs are read as behind and
// linked, and only its own removal takes one out of the count.
func TestAControllerKeepsItsVMsAcrossItsOwnEpoch(t *testing.T) {
	s, _, w, _ := twoMade(t)
	raised := t0.Add(time.Minute)
	same, err := s.linkAs(w, make([]byte, ed25519.PublicKeySize), 2, raised)
	if err != nil {
		t.Fatal(err)
	}
	wantBehind(t, "after the same key's rise", w, 2, raised, true, "s1", "s2")
	if own, listErr := w.List(same); listErr != nil || len(own) != 2 {
		t.Fatalf("the controller is listed %+v, %v at its later epoch; want both of its VMs", own, listErr)
	}
	if err = w.Destroy(same, "s1", 1); err != nil {
		t.Fatal(err)
	}
	wantCounted(t, "after the controller removed one", w, "s2")
	wantBehind(t, "after the controller removed one", w, 2, raised, true, "s2")
	w.CloseLink(same)
	wantBehind(t, "with the controller's link closed", w, 2, raised, false, "s2")
}

// A serve order that raises the team's epoch writes the same time down,
// in the update that stores the order.
func TestAServeOrderThatRaisesTheEpochLeavesVMsBehind(t *testing.T) {
	s, store, w, _ := twoMade(t)
	raised := t0.Add(time.Minute)
	order := checktest.Sign(s.identity, signed.ServeOrder, ServeOrder{
		Version: 1, Operator: "o", CellID: "c", WorkerID: "w", TeamID: behindTeam, Epoch: 2, Action: ActionAssign, Address: "a:1", Seq: 2, IssuedAt: signed.At(t0),
	})
	identity := []ed25519.PublicKey{s.identity.Public().(ed25519.PublicKey)}
	store.fail = true
	if err := w.ApplyAssignment(context.Background(), "o", "c", string(signed.ServeOrder), order, identity, raised); err == nil {
		t.Fatal("a serve order was taken with nothing stored")
	}
	if behind := w.Behind(); len(behind) != 0 {
		t.Fatalf("an order that was not stored left %+v behind", behind)
	}
	store.fail = false
	if err := w.ApplyAssignment(context.Background(), "o", "c", string(signed.ServeOrder), order, identity, raised); err != nil {
		t.Fatal(err)
	}
	for _, read := range []*Worker{w, reopen(t, store, s)} {
		wantCounted(t, "after the order", read, "s1", "s2")
		wantBehind(t, "after the order", read, 2, raised, false, "s1", "s2")
	}
}

// A state stored before the time was kept, whose records are already
// behind, reads them as behind with no time, and no later rise gives them
// one.
func TestARecordBehindBeforeTheTimeWasKeptHasNone(t *testing.T) {
	s, store, w, _ := twoMade(t)
	store.Epochs = map[string]int64{behindTeam: 2}
	w = reopen(t, store, s)
	wantCounted(t, "from the earlier state", w, "s1", "s2")
	wantBehind(t, "from the earlier state", w, 2, time.Time{}, false, "s1", "s2")
	if _, err := s.linkAs(w, otherKey(), 3, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for _, read := range []*Worker{w, reopen(t, store, s)} {
		wantBehind(t, "after a later rise", read, 3, time.Time{}, false, "s1", "s2")
	}
}

// The fence is one team's: the thaw of a controller with another key, at
// the team's later epoch, lifts it for the whole team, the VMs of the
// earlier controller with it, though that controller reads and removes
// none of them.
func TestATeamsThawReachesAnEarlierControllersVMs(t *testing.T) {
	s, _, w, _ := twoMade(t)
	later, err := s.linkAs(w, otherKey(), 2, t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	slice := &fakeSlice{}
	f, err := NewFence(DefaultFenceTimes, slice, &fakeTaps{})
	if err != nil {
		t.Fatal(err)
	}
	team := teamkey.Key(behindTeam)
	if err = f.Recover(context.Background(), []teamkey.Key{team}, t0); err != nil || !slice.frozen || f.State(team) != FenceHeld {
		t.Fatalf("the team is not held after a restart: %v, frozen %v", err, slice.frozen)
	}
	if err = f.Thaw(w, later, t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if slice.frozen || f.State(team) != FenceOpen {
		t.Fatal("the new controller's thaw left the team held")
	}
	wantBehind(t, "with the team thawed", w, 2, t0.Add(time.Minute), false, "s1", "s2")
}
