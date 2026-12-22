package fleetlink

import (
	"crypto/ed25519"
	"time"

	fleet "github.com/3xDevOps/cloudfield/wire/fleet/v1"
)

// Enrolment is this machine's enrolment in the fleet it joined, as dataDir
// holds it now: the key it joined with and the machine certificate for
// that key, checked at now as each report checks it. It is read again at
// each call, so a certificate the fleet service renewed is the one
// returned. It writes nothing.
func Enrolment(dataDir string, now time.Time) (ed25519.PrivateKey, *Joined, fleet.MachineCertificate, error) {
	joined, err := ReadJoined(dataDir)
	if err != nil {
		return nil, nil, fleet.MachineCertificate{}, err
	}
	key, err := loadKey(dataDir)
	if err != nil {
		return nil, nil, fleet.MachineCertificate{}, err
	}
	certificate, err := joined.machineCertificate(joined.MachineCertificate, key.Public().(ed25519.PublicKey), joined.WorkerID, now)
	if err != nil {
		return nil, nil, fleet.MachineCertificate{}, err
	}
	return key, joined, certificate, nil
}
