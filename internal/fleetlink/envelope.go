package fleetlink

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// seal encodes v and signs it as a document of kind.
func seal(key ed25519.PrivateKey, kind signed.Kind, v any) (string, error) {
	payload, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode the %s: %w", kind, err)
	}
	return signed.Seal(key, kind, payload)
}

// decode reads payload, whose signature held, into v.
func decode(kind signed.Kind, payload []byte, v any) error {
	if err := signed.Decode(payload, v); err != nil {
		return fmt.Errorf("%s: %w: update this machine if it is older than the fleet service", kind, err)
	}
	return nil
}

// open checks token as a document of kind signed by key, then decodes it
// into v.
func open(key ed25519.PublicKey, kind signed.Kind, token string, v any) error {
	payload, err := signed.Open(token, kind, key)
	if err != nil {
		return fmt.Errorf("%s: %w", kind, err)
	}
	return decode(kind, payload, v)
}

func encodeKey(key ed25519.PublicKey) string { return base64.RawURLEncoding.EncodeToString(key) }

func decodeKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || signed.CheckKey(b) != nil {
		return nil, errors.New("not an Ed25519 public key in unpadded base64url")
	}
	return b, nil
}
