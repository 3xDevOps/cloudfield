// Package checktest signs and opens test documents in the one envelope of
// the signed documents: base64url(JSON) "." base64url(signature), Ed25519
// over "cloudfield-<kind>-v1", a NUL byte and the JSON. It exists for
// tests of the worker's checks and is not the production verifier.
package checktest

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const maxToken = 8 << 10

func context(kind string) []byte { return []byte("cloudfield-" + kind + "-v1\x00") }

// Sign encodes v and signs it as kind.
func Sign(key ed25519.PrivateKey, kind string, v any) string {
	payload, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	sig := ed25519.Sign(key, append(context(kind), payload...))
	return base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// Verify checks token's signature under key for kind, then decodes its
// payload into dst.
func Verify(key ed25519.PublicKey, kind, token string, dst any) error {
	if len(token) > maxToken {
		return fmt.Errorf("token is %d bytes, limit %d", len(token), maxToken)
	}
	encPayload, encSig, ok := strings.Cut(token, ".")
	if !ok {
		return errors.New("no signature")
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(encPayload)
	if err != nil {
		return fmt.Errorf("payload: %w", err)
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(encSig)
	if err != nil {
		return fmt.Errorf("signature: %w", err)
	}
	if len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, append(context(kind), payload...), sig) {
		return errors.New("signature does not verify")
	}
	return json.Unmarshal(payload, dst)
}
