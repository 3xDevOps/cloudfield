package fleetlink

import (
	"crypto/ed25519"
	"maps"
	"slices"
	"sync/atomic"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
)

// LiveKeys answers with the public keys the Serve it was given to, as
// Options.Keys, trusts at a time: the ones Serve itself would hand to a
// Check at that time, under the same root, scope, floor and dates. The
// zero value is ready, and its methods may be called from any goroutine,
// a Check that Serve is calling included.
//
// It holds keys only while that Serve runs, and none before it, after it
// returned or once it could not keep them: a caller with no key refuses.
// What it holds is on this machine's disk first, so a restart never
// answers with a key that an earlier run had dropped. Within one reply it
// holds the reply's key certificates and floors before any Check is
// called. One Serve at a time uses a LiveKeys.
type LiveKeys struct {
	held atomic.Pointer[trust]
}

// Identity returns the identity keys in force at now, each a copy.
func (k *LiveKeys) Identity(now time.Time) []ed25519.PublicKey {
	return k.keys(fleet.PurposeIdentity, now)
}

// Placement returns the placement keys in force at now, each a copy.
func (k *LiveKeys) Placement(now time.Time) []ed25519.PublicKey {
	return k.keys(fleet.PurposePlacement, now)
}

func (k *LiveKeys) keys(purpose string, now time.Time) []ed25519.PublicKey {
	t := k.held.Load()
	if t == nil {
		return nil
	}
	keys, err := t.publicKeys(purpose, now)
	if err != nil {
		return nil
	}
	return keys
}

// holds says whether what k answers from is what t decides keys by.
func (k *LiveKeys) holds(t *trust) bool {
	h := k.held.Load()
	return h != nil && h.Anchor == t.Anchor && h.Operator == t.Operator && h.CellID == t.CellID &&
		slices.Equal(h.KeyCertificates, t.KeyCertificates) && maps.Equal(h.Floors, t.Floors)
}

// hold makes k answer from a copy of t, which the caller has on disk. The
// copy is never written again, so a read needs no lock.
func (k *LiveKeys) hold(t *trust) {
	k.held.Store(&trust{Anchor: t.Anchor, Operator: t.Operator, CellID: t.CellID,
		KeyCertificates: slices.Clone(t.KeyCertificates), Floors: maps.Clone(t.Floors)})
}
