// Package signed verifies operator documents.
package signed

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// Verify checks a document under the caller's trusted key and expected kind.
// The caller checks scope, sequence and lifetime before applying the result.
func Verify[T any](key ed25519.PublicKey, kind, token string, dst *T) error {
	limit := 8 << 10
	switch kind {
	case "limits", "settings":
		limit = 64 << 10
	case "key-certificate", "floor", "team-certificate", "machine-certificate",
		"deny-list", "owner-statement", "serve-order", "placement-grant",
		"placement-lease", "machine-order", "lease-create", "usage-record":
	default:
		return fmt.Errorf("unknown signed document kind %q", kind)
	}
	if len(token) > limit {
		return fmt.Errorf("signed %s exceeds %d bytes", kind, limit)
	}
	if !edgeproto.ValidEdgeKey(key) {
		return errors.New("invalid document verification key")
	}
	body, signature, ok := strings.Cut(token, ".")
	if !ok || strings.ContainsAny(token, "\r\n") {
		return errors.New("invalid signed document encoding")
	}
	enc := base64.RawURLEncoding.Strict()
	payload, err := enc.DecodeString(body)
	if err != nil {
		return fmt.Errorf("decode %s payload: %w", kind, err)
	}
	sig, err := enc.DecodeString(signature)
	if err != nil {
		return fmt.Errorf("decode %s signature: %w", kind, err)
	}
	if !ed25519.Verify(key, append([]byte("cloudfield-"+kind+"-v1\x00"), payload...), sig) {
		return fmt.Errorf("invalid %s signature", kind)
	}
	var doc T
	if err := json.Unmarshal(payload, &doc); err != nil {
		return fmt.Errorf("decode %s document: %w", kind, err)
	}
	// JSON decoding alone accepts duplicate, unknown and case-folded fields.
	canonical, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("encode %s document: %w", kind, err)
	}
	if !bytes.Equal(payload, canonical) {
		return fmt.Errorf("noncanonical %s document", kind)
	}
	*dst = doc
	return nil
}
