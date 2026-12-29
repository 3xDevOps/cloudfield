package workercheck

import (
	"crypto/ed25519"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// The residents a lease gives this machine are counted over every VM
// record of the team in the class, whoever made it: the VMs of a
// controller whose key was replaced at a later epoch still fill the
// lease the new controller creates under, and none of them is counted
// out by that create.
func TestADisplacedVMStillFillsItsTeamsLease(t *testing.T) {
	lease := vectors(t)["lease"]
	v := newVectorWorld(t, "w1")
	w := v.open()
	v.serve(w)
	l := v.link(w)
	for n := 1; n <= 3; n++ {
		r := vectorAsk(fmt.Sprintf("r%d", n), "standard")
		made, _ := v.made(UnderLease, 12, r, 1, n)
		if _, err := w.CreateUnderLease(l, lease.Envelope, made, r, vectorNow); err != nil {
			t.Fatalf("create %d of this machine's three: %v", n, err)
		}
	}

	host := seeded(5)
	cert := checktest.Sign(seeded(3), signed.TeamCertificate, TeamCertificate{
		Version: 1, Operator: "o", CellID: "c1", TeamID: v.team, Epoch: 8, PublicKey: placementv1.ControllerName(host.Public().(ed25519.PublicKey)),
		IssuedAt: signed.At(vectorNow.Add(-time.Minute)), NotAfter: signed.At(vectorNow.Add(time.Hour)),
	})
	later, _, err := w.OpenLink(cert, host.Public().(ed25519.PublicKey), vectorNow)
	if err != nil {
		t.Fatal(err)
	}
	if displaced := w.Displaced(); len(displaced) != 3 {
		t.Fatalf("after the key changed %+v are displaced; want the earlier controller's three", displaced)
	}
	next, err := placementv1.SignLease(seeded(1), placementv1.Lease{
		Version: 1, Cell: "c1", Team: v.team, Epoch: 8, Class: "standard", Seq: 13,
		Workers:  []placementv1.LeaseWorker{{Worker: "w1", Residents: 3}, {Worker: "w2", Residents: 5}},
		IssuedAt: signed.At(vectorNow.Add(-10 * time.Second)), NotAfter: signed.At(vectorNow.Add(time.Hour)),
	})
	if err != nil {
		t.Fatal(err)
	}
	r := vectorAsk("r4", "standard")
	statement, err := placementv1.SignStatement(host, placementv1.Statement{
		Version: 1, Cell: "c1", Worker: "w1", Team: v.team, Epoch: 8, Under: UnderLease, Seq: 13,
		Session: r.Session, Kind: r.Kind, Class: r.Class, Generation: 1, Shape: r.Shape, EndBy: signed.At(r.EndsAt),
		CreateID: "create0000000004", IssuedAt: signed.At(vectorNow.Add(-10 * time.Second)), CreateBy: signed.At(vectorNow.Add(50 * time.Second)),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.CreateUnderLease(later, next, statement, r, vectorNow)
	wantRefusal(t, "a fourth resident beside the earlier controller's three", err, ErrLeaseFull)
	if held := w.Residents(); len(held) != 3 {
		t.Fatalf("after the refused create the machine counts %+v; want the earlier controller's three", held)
	}
	if own, listErr := w.List(later); listErr != nil || len(own) != 0 {
		t.Fatalf("the new controller is listed %+v, %v", own, listErr)
	}
}
