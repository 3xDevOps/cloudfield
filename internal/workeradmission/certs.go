package workeradmission

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	fleetv1 "github.com/3xDevOps/cloudfield/wire/fleet/v1"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// ErrEvidence refuses a certificate that does not verify under the identity
// keys in force, or is not for the key its connection proved.
var ErrEvidence = errors.New("certificate does not verify for this connection")

// openCertificate reads doc into dst once one of keys signed it as kind.
func openCertificate(doc string, kind signed.Kind, keys []ed25519.PublicKey, dst any) error {
	err := errors.New("no identity key is in force")
	for _, key := range keys {
		var payload []byte
		if payload, err = signed.Open(doc, kind, key); err == nil {
			err = signed.Decode(payload, dst)
			break
		}
	}
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrEvidence, kind, err)
	}
	return nil
}

// window is a certificate's dates as a Validity, with the tolerance every
// reader of a signed document allows between its clock and the signer's.
func window(kind signed.Kind, issued, notAfter time.Time) (Validity, error) {
	if issued.IsZero() || !notAfter.After(issued) || notAfter.Sub(issued) > workercheck.CertificateLife {
		return Validity{}, fmt.Errorf("%w: a %s lives at most %s", ErrEvidence, kind, workercheck.CertificateLife)
	}
	return Validity{NotBefore: issued.Add(-signed.ClockTolerance), NotAfter: notAfter.Add(signed.ClockTolerance)}, nil
}

// machine is what a worker's machine certificate says, once it verified
// for the key the worker proved on its connection.
type machine struct {
	worker, operator, cell string
	valid                  Validity
}

func machineCertificate(doc string, proved ed25519.PublicKey, identity []ed25519.PublicKey) (machine, error) {
	var c fleetv1.MachineCertificate
	if err := openCertificate(doc, signed.MachineCertificate, identity, &c); err != nil {
		return machine{}, err
	}
	switch {
	case c.Version != fleetv1.Version:
		return machine{}, fmt.Errorf("%w: machine certificate version %d", ErrEvidence, c.Version)
	case len(proved) != ed25519.PublicKeySize || c.PublicKey != placementv1.ControllerName(proved):
		return machine{}, fmt.Errorf("%w: the machine certificate is for another key", ErrEvidence)
	case c.WorkerID == "" || c.Operator == "" || c.CellID == "":
		return machine{}, fmt.Errorf("%w: the machine certificate names no worker, operator or cell", ErrEvidence)
	}
	valid, err := window(signed.MachineCertificate, c.IssuedAt.Time, c.NotAfter.Time)
	if err != nil {
		return machine{}, err
	}
	return machine{worker: c.WorkerID, operator: c.Operator, cell: c.CellID, valid: valid}, nil
}

// ControllerCertificate reads the team certificate of the controller that
// holds hostKey, under the identity keys in force, and returns the scope it
// gives this controller and when it holds. It checks no date against a
// clock: Admit does, under its lock.
func ControllerCertificate(doc string, hostKey ed25519.PublicKey, identity []ed25519.PublicKey) (Scope, Validity, error) {
	var c workercheck.TeamCertificate
	if err := openCertificate(doc, signed.TeamCertificate, identity, &c); err != nil {
		return Scope{}, Validity{}, err
	}
	switch {
	case c.Version != workercheck.Version:
		return Scope{}, Validity{}, fmt.Errorf("%w: team certificate version %d", ErrEvidence, c.Version)
	case len(hostKey) != ed25519.PublicKeySize || c.PublicKey != placementv1.ControllerName(hostKey):
		return Scope{}, Validity{}, fmt.Errorf("%w: the team certificate is for another key", ErrEvidence)
	case c.Operator == "" || c.CellID == "" || c.Epoch < 1:
		return Scope{}, Validity{}, fmt.Errorf("%w: the team certificate names no operator, cell or epoch", ErrEvidence)
	}
	if _, err := teamkey.Parse(c.TeamID); err != nil {
		return Scope{}, Validity{}, fmt.Errorf("%w: %w", ErrEvidence, err)
	}
	valid, err := window(signed.TeamCertificate, c.IssuedAt.Time, c.NotAfter.Time)
	if err != nil {
		return Scope{}, Validity{}, err
	}
	return Scope{Operator: c.Operator, Cell: c.CellID, Team: c.TeamID, ControllerKey: c.PublicKey, Epoch: uint64(c.Epoch)}, valid, nil
}
