package workercheck

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// linkAs opens a link of the test team for the controller whose host key
// is key, at epoch.
func (s signers) linkAs(w *Worker, key []byte, epoch int64) (*Link, error) {
	cert := checktest.Sign(s.identity, signed.TeamCertificate, TeamCertificate{
		Version: 1, Operator: "o", CellID: "c", TeamID: "taaaaaaaaaaaa", Epoch: epoch, PublicKey: base64.RawURLEncoding.EncodeToString(key),
		IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
	})
	l, _, err := w.OpenLink(cert, key, t0)
	return l, err
}

// The VMs a team's controller made stay in the machine's own count of
// itself once the team has another controller key at a later epoch. The
// new controller is answered nothing of them and removes none, the
// earlier one gets no link again, and a restart changes none of it: what
// is counted is used until something removes it.
func TestAnEarlierControllersVMsStayCounted(t *testing.T) {
	store := &failingStore{}
	s := keys(t)
	w := reopen(t, store, s)
	s.serve(t, w)
	earlier := s.link(t, w)
	for n, session := range []string{"s1", "s2"} {
		if _, err := w.Create(earlier, s.grant(t, n+1, session), ask(session), t0); err != nil {
			t.Fatal(err)
		}
	}
	counted := func(what string, w *Worker) {
		t.Helper()
		held := w.Residents()
		if len(held) != 2 || held[0] != (Resident{Team: "taaaaaaaaaaaa", Session: "s1", Generation: 1}) || held[1] != (Resident{Team: "taaaaaaaaaaaa", Session: "s2", Generation: 1}) {
			t.Fatalf("%s the machine counts %+v; want both VMs of the earlier controller", what, held)
		}
		if teams := w.Teams(); len(teams) != 1 || teams[0] != "taaaaaaaaaaaa" {
			t.Fatalf("%s the machine has VMs of the teams %q", what, teams)
		}
	}
	counted("before the key changed", w)

	key := make([]byte, ed25519.PublicKeySize)
	key[0] = 1
	later, err := s.linkAs(w, key, 2)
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
	if _, err = s.linkAs(w, make([]byte, ed25519.PublicKeySize), 1); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("the earlier controller's link at its own epoch = %v", err)
	}
	counted("after the key changed", w)
	counted("after a restart", reopen(t, store, s))
}
