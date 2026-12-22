package fleetlink

import (
	"errors"
	"testing"
	"time"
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
