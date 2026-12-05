package edgeagent

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// signedFile, beside ownerFile, records when the edge holding the key
// first proved it holds it on a connection of this server: the ready's
// notices signature verified for this server, the origin it dialed and
// the nonce it drew. Only `cloudfield-server edge trust` removes it,
// through Trust.
const signedFile = "signs.json"

// Frames is when the edge first sent its ready and later control messages
// signed, which also proves it holds the key.
type signedRecord struct {
	Ready  time.Time `json:"ready"`
	Frames time.Time `json:"frames,omitzero"`
}

func (s *State) signedRecord(key ed25519.PublicKey) (signedRecord, error) {
	var r signedRecord
	ok, err := s.read(keyDirFile(key, signedFile), &r)
	if err == nil && ok && r.Ready.IsZero() {
		err = fmt.Errorf("edgeagent: %s holds no time", s.path(keyDirFile(key, signedFile)))
	}
	if err != nil {
		return signedRecord{}, err
	}
	return r, nil
}

// SignedSince is when the edge holding key first proved it holds it on a
// connection of this server, zero when it never did. A record without a
// time is an error, as one that does not parse is.
func (s *State) SignedSince(key ed25519.PublicKey) (time.Time, error) {
	r, err := s.signedRecord(key)
	return r.Ready, err
}

// Signs is SignedSince, and when the edge holding key first signed its
// control messages to this server, zero when it never did.
func (s *State) Signs(key ed25519.PublicKey) (proof, frames time.Time, err error) {
	r, err := s.signedRecord(key)
	return r.Ready, r.Frames, err
}

// recordSigned records that the edge holding key proved it at now, unless
// a proof is recorded already.
func (s *State) recordSigned(key ed25519.PublicKey, now time.Time) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if since, err := s.SignedSince(key); err != nil || !since.IsZero() {
		return err
	}
	return s.write(keyDirFile(key, signedFile), signedRecord{Ready: now.UTC()})
}

// recordFrames records that the edge holding key signed its control
// messages at now, and that it proved the key then unless that is
// recorded already.
func (s *State) recordFrames(key ed25519.PublicKey, now time.Time) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	r, err := s.signedRecord(key)
	if err != nil || !r.Frames.IsZero() {
		return err
	}
	r.Frames = now.UTC()
	if r.Ready.IsZero() {
		r.Ready = r.Frames
	}
	return s.write(keyDirFile(key, signedFile), r)
}

// Trust is what `edge trust` does once its operator typed yes to what it
// showed: was, the pinned key then (nil for none), and since, frames and
// sinceErr, what Signs returned for key then. With key pinned it removes key's
// proof record, so the server accepts connections without the proof again
// until the next one with it; otherwise it pins key, deleting the notices
// stored for the key it replaces and for key, so none survives a change
// of pin, and key's proof record. Replacing a pinned key also cancels the
// claim record, the code and a claim waiting for the edge holding the
// key it replaces. It changes nothing when the pin or the
// record is no longer what was shown.
func (s *State) Trust(key, was ed25519.PublicKey, since, frames time.Time, sinceErr error) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	cur, err := s.pinned()
	if err != nil {
		return err
	}
	now, nowFrames, nowErr := s.Signs(key)
	if !cur.Key.Equal(was) || !now.Equal(since) || !nowFrames.Equal(frames) || (nowErr == nil) != (sinceErr == nil) {
		return errors.New("the pinned edge key or the record of its proof changed since edge trust showed them; nothing changed, run it again")
	}
	if cur.Key.Equal(key) {
		return s.remove(keyDirFile(key, signedFile))
	}
	if len(key) != ed25519.PublicKeySize {
		return fmt.Errorf("edgeagent: edge key is %d bytes, want %d", len(key), ed25519.PublicKeySize)
	}
	if err := s.forgetNotices(cur.Key, key); err != nil {
		return err
	}
	if err := s.remove(keyDirFile(key, signedFile)); err != nil {
		return err
	}
	if cur.Key != nil {
		if err := s.remove(claimFile); err != nil {
			return err
		}
	}
	return s.write(pinFile, pin{Key: key})
}

// verifiedReady is verifiedNotices for a ready from key, the edge key
// this enrollment accepted, that came signed in an envelope when signed
// is set, which it then records. A plain one is refused when the edge
// holding key has signed its control messages before.
func (a *Agent) verifiedReady(key ed25519.PublicKey, origin string, nonce []byte, ready edgeproto.Ready, signed bool) ([]edgeproto.Notice, error) {
	_, since, err := a.state.Signs(key)
	if err != nil {
		return nil, err
	}
	if !signed && !since.IsZero() {
		return nil, fmt.Errorf("the edge at %s presented the pinned key %s but did not sign its control messages on this connection (the ready is not signed); "+
			"it has signed them since %s, and since then this server refuses a connection without them. Ask the edge's operator; "+
			"if they rolled the edge back, update it again or accept it with `sudo cloudfield-server edge trust` "+
			"(with the service's --config <file>, if it has one)",
			origin, edgeproto.EdgeKeyFingerprint(key), since.Format(time.DateOnly))
	}
	notices, err := a.verifiedNotices(key, origin, nonce, ready)
	if err != nil || !signed || !since.IsZero() {
		return notices, err
	}
	return notices, a.state.recordFrames(key, time.Now())
}

// verifiedNotices checks ready's notices signature, made with key for this
// server, the origin it dialed and nonce, over the notices as sent; a
// list that decoded with an error does not verify. It returns the notices
// this build knows when it verifies, recording the first such proof, and
// nil when it does not, unless the edge holding key has proved it before:
// then the connection is refused.
func (a *Agent) verifiedNotices(key ed25519.PublicKey, origin string, nonce []byte, ready edgeproto.Ready) ([]edgeproto.Notice, error) {
	verr := ready.Notices.Err
	if verr == nil {
		verr = edgeproto.VerifyNotices(key, a.serverID, origin, nonce, ready.Notices.Sent, ready.NoticesSignature)
	}
	since, err := a.state.SignedSince(key)
	if err != nil {
		return nil, err
	}
	switch {
	case verr == nil && since.IsZero():
		return ready.Notices.Known(), a.state.recordSigned(key, time.Now())
	case verr == nil:
		return ready.Notices.Known(), nil
	case since.IsZero():
		return nil, nil
	}
	return nil, fmt.Errorf("the edge at %s presented the pinned key %s but did not prove on this connection that it holds it (%w); "+
		"it first proved it on %s, and since then this server refuses a connection without the proof. Ask the edge's operator; "+
		"if they rolled the edge back to a release that does not prove it, accept it with `sudo cloudfield-server edge trust` "+
		"(with the service's --config <file>, if it has one)",
		origin, edgeproto.EdgeKeyFingerprint(key), verr, since.Format(time.DateOnly))
}
