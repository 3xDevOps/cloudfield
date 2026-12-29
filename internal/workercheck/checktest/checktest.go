// Package checktest signs test documents. The repository holds no signer
// of its own for the kinds the worker's checks read: this one is for their
// tests.
package checktest

import (
	"crypto/ed25519"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// Sign encodes v and signs it as kind.
func Sign(key ed25519.PrivateKey, kind signed.Kind, v any) string {
	payload, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	doc, err := signed.Seal(key, kind, payload)
	if err != nil {
		panic(err)
	}
	return doc
}
