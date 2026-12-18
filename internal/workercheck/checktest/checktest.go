// Package checktest signs test documents the way internal/signed reads
// them. The repository holds no signer of its own: this one is for tests
// of the worker's checks.
package checktest

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
)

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
