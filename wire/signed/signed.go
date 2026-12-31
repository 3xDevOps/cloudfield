// Package signed is the one envelope every signed document travels in:
//
//	base64url(payload) "." base64url(signature)
//
// Both parts are unpadded. The payload is compact JSON. The signature is
// Ed25519 over "cloudfield-<kind>-v1", a NUL byte, then the payload bytes
// as sent. A reader names the kind it expects and the key it trusts for
// it, and checks the signature before it parses the payload.
package signed

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"filippo.io/edwards25519"
)

// Kind is a kind of signed document. A signature over one kind is none
// over another.
type Kind string

// The kinds, by the purpose of the key that signs each.
const (
	KeyCertificate Kind = "key-certificate"
	Floor          Kind = "floor"

	TeamCertificate    Kind = "team-certificate"
	MachineCertificate Kind = "machine-certificate"
	DenyList           Kind = "deny-list"
	OwnerStatement     Kind = "owner-statement"
	ServeOrder         Kind = "serve-order"

	Limits   Kind = "limits"
	Settings Kind = "settings"

	PlacementGrant Kind = "placement-grant"
	PlacementLease Kind = "placement-lease"
	MachineOrder   Kind = "machine-order"

	LeaseCreate Kind = "lease-create"

	WorkerJoin   Kind = "worker-join"
	WorkerReport Kind = "worker-report"

	WorkerResourceSubscribe Kind = "worker-resource-subscribe"
	WorkerResourceSample    Kind = "worker-resource-sample"
	UsageRecord             Kind = "usage-record"
	DeliveryRecord          Kind = "delivery-record"

	WorkerInventory        Kind = "worker-inventory"
	WorkerInventoryRequest Kind = "worker-inventory-request"

	ControllerSnapshot Kind = "controller-snapshot"

	ProviderEnrolment  Kind = "provider-enrolment"
	ProviderDisk       Kind = "provider-disk"
	ProviderAttachment Kind = "provider-attachment"
	ProviderFence      Kind = "provider-fence"
	ProviderCutover    Kind = "provider-cutover"
)

// MaxBytes is the longest envelope a reader takes, and MaxLargeBytes the
// longest of the two large kinds, Limits and Settings.
const (
	MaxBytes      = 8192
	MaxLargeBytes = 65536
)

// ClockTolerance is how far apart a signer's and a reader's clocks may be:
// a reader takes a document this long before its start and after its end.
const ClockTolerance = 30 * time.Second

var encoding = base64.RawURLEncoding.Strict()

// limit is the longest envelope of kind; 0 for a kind this package does
// not know.
func limit(kind Kind) int {
	switch kind {
	case Limits, Settings:
		return MaxLargeBytes
	case KeyCertificate, Floor, TeamCertificate, MachineCertificate, DenyList, OwnerStatement, ServeOrder,
		PlacementGrant, PlacementLease, MachineOrder, LeaseCreate, WorkerJoin, WorkerReport,
		WorkerResourceSubscribe, WorkerResourceSample, UsageRecord, DeliveryRecord,
		WorkerInventory, WorkerInventoryRequest, ControllerSnapshot,
		ProviderEnrolment, ProviderDisk, ProviderAttachment, ProviderFence, ProviderCutover:
		return MaxBytes
	}
	return 0
}

// CheckKey refuses a public key that is not a point of the curve or is of
// small order: under such a key a signature can verify for many payloads.
func CheckKey(key ed25519.PublicKey) error {
	if len(key) != ed25519.PublicKeySize {
		return fmt.Errorf("signed: a public key is %d bytes, not %d", ed25519.PublicKeySize, len(key))
	}
	p, err := new(edwards25519.Point).SetBytes(key)
	if err != nil {
		return errors.New("signed: the public key is not a point of the curve")
	}
	if p.MultByCofactor(p).Equal(edwards25519.NewIdentityPoint()) == 1 {
		return errors.New("signed: the public key is of small order")
	}
	return nil
}

func message(kind Kind, payload []byte) []byte {
	m := make([]byte, 0, len(kind)+16+len(payload))
	m = append(m, "cloudfield-"...)
	m = append(m, kind...)
	m = append(m, "-v1\x00"...)
	return append(m, payload...)
}

// decode reads one part of an envelope. The standard decoder skips line
// ends, so the alphabet is checked first.
func decode(part string) ([]byte, error) {
	for i := range len(part) {
		c := part[i]
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return nil, fmt.Errorf("byte %d is outside the base64url alphabet", i)
		}
	}
	return encoding.DecodeString(part)
}

// Seal signs payload as a document of kind.
func Seal(key ed25519.PrivateKey, kind Kind, payload []byte) (string, error) {
	max := limit(kind)
	if max == 0 {
		return "", fmt.Errorf("signed: %q is not a kind of document", kind)
	}
	if len(key) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("signed: a private key is %d bytes, not %d", ed25519.PrivateKeySize, len(key))
	}
	doc := encoding.EncodeToString(payload) + "." + encoding.EncodeToString(ed25519.Sign(key, message(kind, payload)))
	if len(doc) > max {
		return "", fmt.Errorf("signed: the document is %d bytes, over the limit of %d", len(doc), max)
	}
	return doc, nil
}

// Open returns the payload of doc once its signature under key, as a
// document of kind, is good. The caller chooses kind and key from what it
// expects and trusts, never from the document. Open parses nothing of the
// payload.
func Open(doc string, kind Kind, key ed25519.PublicKey) ([]byte, error) {
	max := limit(kind)
	if max == 0 {
		return nil, fmt.Errorf("signed: %q is not a kind of document", kind)
	}
	if err := CheckKey(key); err != nil {
		return nil, err
	}
	if len(doc) > max {
		return nil, fmt.Errorf("signed: the document is %d bytes, over the limit of %d", len(doc), max)
	}
	body, sig, ok := strings.Cut(doc, ".")
	if !ok {
		return nil, errors.New("signed: the document is not payload, a dot, then signature")
	}
	payload, err := decode(body)
	if err != nil {
		return nil, fmt.Errorf("signed: the payload is not unpadded base64url: %w", err)
	}
	signature, err := decode(sig)
	if err != nil {
		return nil, fmt.Errorf("signed: the signature is not unpadded base64url: %w", err)
	}
	if len(signature) != ed25519.SignatureSize || !ed25519.Verify(key, message(kind, payload), signature) {
		return nil, errors.New("signed: the signature is not this key's over this kind of document")
	}
	return payload, nil
}

// Decode reads payload, which Open returned, into v. It refuses a field v
// does not have, data after the value, and a payload that is not v's own
// encoding byte for byte: compact JSON in the order of v's fields.
func Decode(payload []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("signed: %w", err)
	}
	again, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("signed: %w", err)
	}
	if !bytes.Equal(again, payload) {
		return errors.New("signed: the payload is not in its signer's encoding")
	}
	return nil
}

// Time is a time in a payload: UTC, to the second, written as RFC 3339
// with a Z. A reader refuses any other form.
type Time struct{ time.Time }

// At returns t as a payload carries it.
func At(t time.Time) Time { return Time{t.UTC().Truncate(time.Second)} }

func (t Time) MarshalJSON() ([]byte, error) {
	return []byte(`"` + t.UTC().Truncate(time.Second).Format(time.RFC3339) + `"`), nil
}

func (t *Time) UnmarshalJSON(b []byte) error {
	s := string(b)
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return errors.New("signed: a time is a string")
	}
	s = s[1 : len(s)-1]
	parsed, err := time.Parse(time.RFC3339, s)
	if err != nil || parsed.UTC().Format(time.RFC3339) != s {
		return fmt.Errorf("signed: time %q is not UTC RFC 3339 to the second", s)
	}
	t.Time = parsed.UTC()
	return nil
}
