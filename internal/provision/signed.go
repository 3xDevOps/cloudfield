package provision

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// maxTokenSize bounds a signed document.
const maxTokenSize = 8 << 10

// Verification errors. open wraps them with detail; test with errors.Is.
var (
	ErrMalformed = errors.New("signed document is malformed")
	ErrSignature = errors.New("signature is not from the expected key")
)

// open checks token against key as a signed document of kind, then
// decodes its payload into dst. A token is base64url(payload) "."
// base64url(signature), unpadded, where the signature covers
// "cloudfield-<kind>-v1\x00" || payload. The caller chooses kind and key;
// nothing in the payload does. The signature is checked before the
// payload is parsed, and the payload must be exactly what encoding dst
// writes, so a document has one accepted form.
func open(key ed25519.PublicKey, kind, token string, dst any) error {
	if !edgeproto.ValidEdgeKey(key) {
		return fmt.Errorf("provision: the key for %s is not an Ed25519 public key, or is of small order", kind)
	}
	if len(token) > maxTokenSize {
		return fmt.Errorf("%w: %s is %d bytes, limit %d", ErrMalformed, kind, len(token), maxTokenSize)
	}
	encPayload, encSig, ok := strings.Cut(token, ".")
	if !ok {
		return fmt.Errorf("%w: %s has no signature", ErrMalformed, kind)
	}
	payload, err := decode(encPayload)
	if err != nil {
		return fmt.Errorf("%w: %s payload: %v", ErrMalformed, kind, err)
	}
	sig, err := decode(encSig)
	if err != nil {
		return fmt.Errorf("%w: %s signature: %v", ErrMalformed, kind, err)
	}
	if len(sig) != ed25519.SignatureSize || !ed25519.Verify(key, append(signingContext(kind), payload...), sig) {
		return fmt.Errorf("%w: %s", ErrSignature, kind)
	}
	if err = json.Unmarshal(payload, dst); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrMalformed, kind, err)
	}
	again, err := json.Marshal(dst)
	if err != nil {
		return fmt.Errorf("%w: %s: %v", ErrMalformed, kind, err)
	}
	if string(again) != string(payload) {
		return fmt.Errorf("%w: %s is not in its one accepted encoding", ErrMalformed, kind)
	}
	return nil
}

// decode decodes unpadded base64url in its one form. The strict decoder
// alone passes over CR and LF.
func decode(s string) ([]byte, error) {
	if strings.ContainsAny(s, "\r\n") {
		return nil, errors.New("line break in base64url")
	}
	return base64.RawURLEncoding.Strict().DecodeString(s)
}

func signingContext(kind string) []byte {
	return []byte("cloudfield-" + kind + "-v1\x00")
}

// Sign encodes payload and signs it with key as a document of kind, in
// the form open reads. The programs that issue these documents are not in
// this repository; tests and local tooling sign with it.
func Sign(key ed25519.PrivateKey, kind string, payload any) (string, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("provision: encode %s: %w", kind, err)
	}
	sig := ed25519.Sign(key, append(signingContext(kind), data...))
	token := base64.RawURLEncoding.EncodeToString(data) + "." + base64.RawURLEncoding.EncodeToString(sig)
	if len(token) > maxTokenSize {
		return "", fmt.Errorf("provision: signed %s is %d bytes, limit %d", kind, len(token), maxTokenSize)
	}
	return token, nil
}
