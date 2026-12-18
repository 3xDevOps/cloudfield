package fleetlink

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// maxToken bounds an encoded signed document.
const maxToken = 8 << 10

// clockSkew is the tolerance on every time a document carries.
const clockSkew = 30 * time.Second

const tokenAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_."

var errSignature = errors.New("the signature is not from the expected key")

func signContext(kind string) []byte { return []byte("cloudfield-" + kind + "-v1\x00") }

// sign encodes v and signs it as a document of kind: the payload and the
// signature in unpadded base64url with a dot between, the signature over
// the kind's context and the payload's exact bytes.
func sign(key ed25519.PrivateKey, kind string, v any) (string, error) {
	payload, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode the %s: %w", kind, err)
	}
	sig := ed25519.Sign(key, append(signContext(kind), payload...))
	token := base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(sig)
	if len(token) > maxToken {
		return "", fmt.Errorf("the signed %s is %d bytes, limit %d", kind, len(token), maxToken)
	}
	return token, nil
}

// open checks token as a document of kind signed by key and decodes it
// into v. The signature is checked before the payload is parsed, and the
// payload must be the encoding this build writes for v: a document with a
// field this build does not know, or in another order, is refused.
func open(key ed25519.PublicKey, kind, token string, v any) error {
	if !edgeproto.ValidEdgeKey(key) {
		return fmt.Errorf("the key for the %s is not a usable Ed25519 key", kind)
	}
	if len(token) > maxToken {
		return fmt.Errorf("the %s is %d bytes, limit %d", kind, len(token), maxToken)
	}
	// encoding/base64 skips line breaks, which no document carries.
	if strings.Trim(token, tokenAlphabet) != "" {
		return fmt.Errorf("the %s holds a character that is not base64url or a dot", kind)
	}
	encPayload, encSig, ok := strings.Cut(token, ".")
	if !ok {
		return fmt.Errorf("the %s has no signature", kind)
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(encPayload)
	if err != nil {
		return fmt.Errorf("the %s is not base64url: %w", kind, err)
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(encSig)
	if err != nil {
		return fmt.Errorf("the signature of the %s is not base64url: %w", kind, err)
	}
	if len(sig) != ed25519.SignatureSize || !ed25519.Verify(key, append(signContext(kind), payload...), sig) {
		return fmt.Errorf("%s: %w", kind, errSignature)
	}
	if err := json.Unmarshal(payload, v); err != nil {
		return fmt.Errorf("decode the %s: %w", kind, err)
	}
	again, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode the %s: %w", kind, err)
	}
	if !bytes.Equal(again, payload) {
		return fmt.Errorf("the %s is not in the form this machine reads: update this machine", kind)
	}
	return nil
}

func encodeKey(key ed25519.PublicKey) string { return base64.RawURLEncoding.EncodeToString(key) }

func decodeKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || !edgeproto.ValidEdgeKey(b) {
		return nil, errors.New("not an Ed25519 public key in unpadded base64url")
	}
	return b, nil
}
