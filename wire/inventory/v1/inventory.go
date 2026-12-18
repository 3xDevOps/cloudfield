// Package inventoryv1 is version 1 of how a worker tells the fleet service
// that enrolled it what it holds: the links it serves, every VM a
// controller created on it, the leases it counts against, and each
// create, end and refusal since the service last wrote them down.
// docs/worker-inventory.md describes it.
//
// The worker signs everything it sends with the key of its machine
// certificate. The service's answers are not signed: they are trusted as
// far as the pinned connection they arrive on.
package inventoryv1

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
)

// Version is the format this package writes and reads.
const Version = 1

// NonceBytes is the length of a worker's nonce and of a challenge, which
// travel in unpadded base64url.
const NonceBytes = 32

// Enrolment is who a worker is to its fleet service: every signed message
// names all four, and a reader takes them from what it holds for the
// worker, never from the message.
type Enrolment struct {
	Operator string `json:"operator"`
	Cell     string `json:"cell"`
	Worker   string `json:"worker"`
	// Certificate is CertificateDigest of the worker's current machine
	// certificate. A renewed certificate is another enrolment.
	Certificate string `json:"certificate"`
}

// CertificateDigest is the SHA-256, in lowercase hex, of a machine
// certificate's envelope.
func CertificateDigest(envelope string) string {
	sum := sha256.Sum256([]byte(envelope))
	return hex.EncodeToString(sum[:])
}

var workerID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func (e Enrolment) validate() error {
	switch {
	case e.Operator == "" || e.Cell == "":
		return errors.New("inventory: operator and cell are both set")
	case !workerID.MatchString(e.Worker):
		return errors.New("inventory: a worker id is 1 to 63 of a-z, 0-9 and -, and does not start with -")
	case !isDigest(e.Certificate):
		return errors.New("inventory: certificate is a SHA-256 in lowercase hex")
	}
	return nil
}

// Applied is what the service has durably applied for a worker: the seq
// and digest of the last snapshot it settled and the number of the last
// event that snapshot carried it to. The zero value is a worker with
// nothing settled. A worker forgets an event only once an Applied at or
// past it is the exact tuple of a snapshot it sent.
type Applied struct {
	Seq    uint64 `json:"seq"`
	Digest string `json:"digest"`
	Cursor uint64 `json:"cursor"`
}

func (a Applied) validate() error {
	switch {
	case a.Seq == 0 && (a.Digest != "" || a.Cursor != 0):
		return errors.New("inventory: before the first snapshot nothing is applied")
	case a.Seq != 0 && !isDigest(a.Digest):
		return errors.New("inventory: an applied digest is a SHA-256 in lowercase hex")
	}
	return nil
}

// Staged is the chain of event batches the service holds for a worker
// past what it has applied: the number of the last event staged and the
// digest of the batch that ends with it. The zero value is no chain. A
// staged chain lets an upload resume and nothing else: it settles nothing
// and frees nothing.
type Staged struct {
	Through uint64 `json:"through"`
	Digest  string `json:"digest"`
}

func (s Staged) validate(a Applied) error {
	switch {
	case s.Digest == "" && s.Through != 0:
		return errors.New("inventory: a staged chain has a digest")
	case s.Digest == "":
		return nil
	case !isDigest(s.Digest):
		return errors.New("inventory: a staged digest is a SHA-256 in lowercase hex")
	case s.Through <= a.Cursor:
		return errors.New("inventory: a staged chain ends past what is applied")
	}
	return nil
}

func isDigest(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size && s == strings.ToLower(s)
}

func isNonce(s string) bool {
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(b) == NonceBytes && !strings.ContainsAny(s, "\r\n")
}
