package fleetlink

import (
	"bytes"
	"errors"
	"os"
	"testing"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
)

// The enrolment is the key the machine joined with and the certificate the
// join stored for it, and no certificate past its end.
func TestEnrolmentIsTheKeyAndCertificateTheJoinStored(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	held, err := loadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	key, joined, certificate, err := Enrolment(dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !key.Equal(held) || certificate.PublicKey != pub(held) {
		t.Errorf("the enrolment's key is not the one the machine joined with, or its certificate names another: %q", certificate.PublicKey)
	}
	if joined.WorkerID != testWorker || certificate.WorkerID != testWorker || certificate.Operator != testOperator || certificate.CellID != testCell {
		t.Errorf("the enrolment is of worker %q, certified as %q of %q in %q", joined.WorkerID, certificate.WorkerID, certificate.Operator, certificate.CellID)
	}
	if certificate.NotAfter.IsZero() || joined.MachineCertificate == "" {
		t.Errorf("the enrolment has no certificate or no end: %+v", certificate)
	}

	if _, _, _, err = Enrolment(dir, time.Now().Add(48*time.Hour)); err == nil {
		t.Error("an enrolment was returned after its certificate's end")
	}
	if _, _, _, err = Enrolment(t.TempDir(), time.Now()); !errors.Is(err, ErrNotJoined) {
		t.Errorf("the enrolment of a machine that joined nothing = %v, want ErrNotJoined", err)
	}
}

func TestEnrolmentWithMatchingNames(t *testing.T) {
	fleets := [2]*fakeFleet{newFakeFleet(t), newFakeFleet(t)}
	fleets[1].root, fleets[1].identity, fleets[1].placement = testKey(4), testKey(5), testKey(6)
	dirs := [2]string{joinTest(t, fleets[0]), joinTest(t, fleets[1])}
	for i, name := range []string{"first", "second"} {
		t.Run(name, func(t *testing.T) {
			dir := dirs[i]
			key, local, cert, err := Enrolment(dir, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if cert.Operator != testOperator || cert.CellID != testCell || cert.WorkerID != testWorker || cert.PublicKey != pub(key) {
				t.Fatal("unexpected local enrolment")
			}
			other, err := ReadJoined(dirs[1-i])
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct{ name, document string }{
				{"issuer", fleets[1-i].machineCertificate(cert.PublicKey, nil)},
				{"worker", other.MachineCertificate},
				{"cell", fleets[i].machineCertificate(cert.PublicKey, func(c *fleet.MachineCertificate) { c.CellID = "cell-test-2" })},
				{"version", fleets[i].machineCertificate(cert.PublicKey, func(c *fleet.MachineCertificate) { c.Version++ })},
			} {
				candidate := *local
				candidate.MachineCertificate = tc.document
				for attempt := range 2 {
					if err := candidate.save(dir); err != nil {
						t.Fatal(err)
					}
					before, err := os.ReadFile(joinedPath(dir))
					if err != nil {
						t.Fatal(err)
					}
					got, joined, machine, err := Enrolment(dir, time.Now())
					after, readErr := os.ReadFile(joinedPath(dir))
					if readErr != nil || !bytes.Equal(before, after) {
						t.Fatalf("%s changed the saved record: %v", tc.name, readErr)
					}
					if err == nil || got != nil || joined != nil || machine.PublicKey != "" {
						t.Errorf("%s attempt %d: expected no enrolment", tc.name, attempt+1)
					}
				}
			}
			if err := local.save(dir); err != nil {
				t.Fatal(err)
			}
			got, _, restored, restoreErr := Enrolment(dir, time.Now())
			if restoreErr != nil || !key.Equal(got) || restored.PublicKey != cert.PublicKey {
				t.Fatalf("restoring local enrolment: %v", restoreErr)
			}
		})
	}
}
