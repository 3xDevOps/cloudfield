package edgeagent

import (
	"crypto/ed25519"
	"fmt"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// signedFile, beside ownerFile, records when the edge holding the key
// first proved it holds it on a connection of this server: the ready's
// notices signature verified for this server, the origin it dialed and
// the nonce it drew. Only `cloudfield-server edge trust` removes it,
// through Pin or ClearSigned.
const signedFile = "signs.json"

type signedRecord struct {
	Ready time.Time `json:"ready"`
}

// SignedSince is when the edge holding key first proved it holds it on a
// connection of this server, zero when it never did.
func (s *State) SignedSince(key ed25519.PublicKey) (time.Time, error) {
	var r signedRecord
	_, err := s.read(keyDirFile(key, signedFile), &r)
	return r.Ready, err
}

// recordSigned records that the edge holding key proved it at now, unless
// a proof is recorded already.
func (s *State) recordSigned(key ed25519.PublicKey, now time.Time) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	var r signedRecord
	if ok, err := s.read(keyDirFile(key, signedFile), &r); err != nil || ok {
		return err
	}
	return s.write(keyDirFile(key, signedFile), signedRecord{Ready: now.UTC()})
}

// ClearSigned removes the record that the edge holding key proved it, so
// the server accepts connections without the proof again until the next
// one with it.
func (s *State) ClearSigned(key ed25519.PublicKey) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	return s.remove(keyDirFile(key, signedFile))
}

// verifiedNotices checks ready's notices signature, made with key for this
// server, the origin it dialed and nonce. It returns the notices when it
// verifies, recording the first such proof, and nil when it does not,
// unless the edge holding key has proved it before: then the connection
// is refused.
func (a *Agent) verifiedNotices(key ed25519.PublicKey, origin string, nonce []byte, ready edgeproto.Ready) ([]edgeproto.Notice, error) {
	verr := edgeproto.VerifyNotices(key, a.serverID, origin, nonce, ready.Notices, ready.NoticesSignature)
	since, err := a.state.SignedSince(key)
	if err != nil {
		return nil, err
	}
	switch {
	case verr == nil && since.IsZero():
		return ready.Notices, a.state.recordSigned(key, time.Now())
	case verr == nil:
		return ready.Notices, nil
	case since.IsZero():
		return nil, nil
	}
	return nil, fmt.Errorf("the edge at %s presented the pinned key %s but did not prove on this connection that it holds it (%w); "+
		"it first proved it on %s, and since then this server refuses a connection without the proof. Ask the edge's operator; "+
		"if they rolled the edge back to a release that does not prove it, accept it with `sudo cloudfield-server edge trust` "+
		"(with the service's --config <file>, if it has one)",
		origin, edgeproto.EdgeKeyFingerprint(key), verr, since.Format(time.DateOnly))
}
