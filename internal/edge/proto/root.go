package edgeproto

import (
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"filippo.io/edwards25519"
)

// A root key signs only certificates; the edge's signing key signs
// introductions and root-ready signatures.
const (
	rootCertContext  = "cloudfield-edge-root-cert-v1\x00"
	rootIntroContext = "cloudfield-edge-root-intro-v1\x00"
	rootReadyContext = "cloudfield-edge-root-ready-v1\x00"
)

// maxEdgeName bounds an edge name.
const maxEdgeName = 64

// RootCert is the root key Root's signed statement that Key is signing key
// number Seq of the edge named Edge. The first key is number 1.
type RootCert struct {
	Edge     string            `json:"edge"`
	Root     ed25519.PublicKey `json:"root"`
	Seq      uint64            `json:"seq"`
	Key      ed25519.PublicKey `json:"key"`
	IssuedAt time.Time         `json:"issued_at"` // display only
}

// RootIntro is the signing key Key's signed statement that the root key of
// the edge named Edge is Root. It is used only beside a RootCert from Root
// for Edge and Key.
type RootIntro struct {
	Edge     string            `json:"edge"`
	Key      ed25519.PublicKey `json:"key"`
	Root     ed25519.PublicKey `json:"root"`
	IssuedAt time.Time         `json:"issued_at"` // display only
}

// ErrRootScope is a certificate or introduction, signed by the key it was
// checked under, that names another root, edge or signing key.
var ErrRootScope = errors.New("certificate or introduction is for another root, edge or key")

// ValidEdgeKey reports whether key is an Ed25519 public key of a point not
// of small order. An edge's key is a multiple of the base point; under a
// point of small order, signatures forged without any private key verify.
func ValidEdgeKey(key []byte) bool {
	a, err := new(edwards25519.Point).SetBytes(key)
	return err == nil && a.MultByCofactor(a).Equal(edwards25519.NewIdentityPoint()) == 0
}

// validEdgeName reports whether name is 1 to maxEdgeName letters, digits,
// dots and dashes. It is never an origin, which edge move changes.
func validEdgeName(name string) bool {
	return name != "" && len(name) <= maxEdgeName && strings.Trim(name,
		"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-") == ""
}

// validRootPair checks what a certificate and an introduction share: an
// edge name, and a root and a signing key that are distinct keys not of
// small order, so the root never acts as a signing key.
func validRootPair(edge string, root, key ed25519.PublicKey) error {
	switch {
	case !validEdgeName(edge):
		return fmt.Errorf("edge name %q is not 1 to %d letters, digits, dots and dashes", edge, maxEdgeName)
	case !ValidEdgeKey(root):
		return errors.New("root is not an Ed25519 public key, or is of small order")
	case !ValidEdgeKey(key):
		return errors.New("signing key is not an Ed25519 public key, or is of small order")
	case root.Equal(key):
		return errors.New("signing key is the root key")
	}
	return nil
}

// validRootToken reports whether signed holds only the base64url alphabet
// and the separator. Base64 decoding skips CR and LF, so without this one
// certificate would have several spellings, and a certificate is compared
// byte for byte.
func validRootToken(signed string) bool {
	return strings.Trim(signed,
		"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.") == ""
}

// signedAs refuses a verified payload of signed other than the JSON
// signPayload writes for v. Go's decoder matches keys without case and
// keeps the last duplicate, so another reader of the same signed bytes
// could see another key or root.
func signedAs(signed string, v any) error {
	payload, _, err := splitSigned(signed)
	if err != nil {
		return err
	}
	want, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrGrantMalformed, err)
	}
	if !bytes.Equal(payload, want) {
		return fmt.Errorf("%w: the payload is not in its signer's encoding", ErrGrantMalformed)
	}
	return nil
}

func (c RootCert) canonical() RootCert {
	c.IssuedAt = c.IssuedAt.UTC()
	return c
}

func (i RootIntro) canonical() RootIntro {
	i.IssuedAt = i.IssuedAt.UTC()
	return i
}

func (c RootCert) validate() error {
	if c.Seq == 0 {
		return errors.New("certificate number is 0")
	}
	return validRootPair(c.Edge, c.Root, c.Key)
}

func (i RootIntro) validate() error {
	return validRootPair(i.Edge, i.Root, i.Key)
}

// SignRootCert signs c with the root key, which must be c.Root, in the
// encoding of SignGrant under its own context.
func SignRootCert(root ed25519.PrivateKey, c RootCert) (string, error) {
	c = c.canonical()
	if err := c.validate(); err != nil {
		return "", fmt.Errorf("edgeproto: sign root certificate: %w", err)
	}
	if !c.Root.Equal(root.Public().(ed25519.PublicKey)) {
		return "", errors.New("edgeproto: sign root certificate: it names another root key")
	}
	return signPayload(root, rootCertContext, "root certificate", c)
}

// VerifyRootCert checks signed against the root key root, then that it is
// a certificate of the edge named edge under that root. The caller
// compares Key and Seq with what it holds.
func VerifyRootCert(root ed25519.PublicKey, edge, signed string) (RootCert, error) {
	if !ValidEdgeKey(root) {
		return RootCert{}, fmt.Errorf("%w: root certificate: the root is not an Ed25519 public key, or is of small order", ErrGrantMalformed)
	}
	if !validRootToken(signed) {
		return RootCert{}, fmt.Errorf("%w: root certificate: a byte outside base64url and the separator", ErrGrantMalformed)
	}
	var c RootCert
	if err := openPayload(root, rootCertContext, signed, &c); err != nil {
		return RootCert{}, fmt.Errorf("root certificate: %w", err)
	}
	if err := signedAs(signed, c.canonical()); err != nil {
		return RootCert{}, fmt.Errorf("root certificate: %w", err)
	}
	if err := c.validate(); err != nil {
		return RootCert{}, fmt.Errorf("%w: root certificate: %v", ErrGrantMalformed, err)
	}
	switch {
	case !c.Root.Equal(root):
		return RootCert{}, fmt.Errorf("%w: the certificate names the root %s, want %s", ErrRootScope, EdgeKeyFingerprint(c.Root), EdgeKeyFingerprint(root))
	case c.Edge != edge:
		return RootCert{}, fmt.Errorf("%w: the certificate names the edge %q, want %q", ErrRootScope, c.Edge, edge)
	}
	return c, nil
}

// SignRootIntro signs i with the signing key, which must be i.Key, in the
// encoding of SignGrant under its own context.
func SignRootIntro(key ed25519.PrivateKey, i RootIntro) (string, error) {
	i = i.canonical()
	if err := i.validate(); err != nil {
		return "", fmt.Errorf("edgeproto: sign root introduction: %w", err)
	}
	if !i.Key.Equal(key.Public().(ed25519.PublicKey)) {
		return "", errors.New("edgeproto: sign root introduction: it names another signing key")
	}
	return signPayload(key, rootIntroContext, "root introduction", i)
}

// VerifyRootIntro checks signed against the signing key key, then that the
// introduction names key as its signer.
func VerifyRootIntro(key ed25519.PublicKey, signed string) (RootIntro, error) {
	if !ValidEdgeKey(key) {
		return RootIntro{}, fmt.Errorf("%w: root introduction: the key is not an Ed25519 public key, or is of small order", ErrGrantMalformed)
	}
	if !validRootToken(signed) {
		return RootIntro{}, fmt.Errorf("%w: root introduction: a byte outside base64url and the separator", ErrGrantMalformed)
	}
	var i RootIntro
	if err := openPayload(key, rootIntroContext, signed, &i); err != nil {
		return RootIntro{}, fmt.Errorf("root introduction: %w", err)
	}
	if err := signedAs(signed, i.canonical()); err != nil {
		return RootIntro{}, fmt.Errorf("root introduction: %w", err)
	}
	if err := i.validate(); err != nil {
		return RootIntro{}, fmt.Errorf("%w: root introduction: %v", ErrGrantMalformed, err)
	}
	if !i.Key.Equal(key) {
		return RootIntro{}, fmt.Errorf("%w: the introduction names the key %s, it is signed by %s", ErrRootScope, EdgeKeyFingerprint(i.Key), EdgeKeyFingerprint(key))
	}
	return i, nil
}

// rootReadyMessage is what the signing key signs for a Ready's certificate
// and introduction: "cloudfield-edge-root-ready-v1\x00" || server id || "\x00"
// || origin || "\x00" || nonce || len(cert) || cert || len(intro) ||
// intro, each length 4 bytes big-endian. The nonce has a fixed size and
// neither the server id nor the origin can hold a NUL byte.
func rootReadyMessage(serverID, origin string, nonce []byte, cert, intro string) []byte {
	msg := []byte(rootReadyContext)
	msg = append(msg, serverID...)
	msg = append(msg, 0)
	msg = append(msg, origin...)
	msg = append(msg, 0)
	msg = append(msg, nonce...)
	for _, f := range []string{cert, intro} {
		msg = binary.BigEndian.AppendUint32(msg, uint32(len(f)))
		msg = append(msg, f...)
	}
	return msg
}

func checkRootReady(serverID, origin string, nonce []byte, cert, intro string) error {
	switch {
	case len(nonce) != NonceSize || !ValidServerID(serverID):
		return errors.New("edgeproto: a root-ready signature is for a server id and the nonce it drew")
	case strings.Contains(origin, "\x00"):
		return errors.New("edgeproto: a root-ready signature's origin holds a NUL byte")
	case len(cert) > MaxGrantSize || len(intro) > MaxGrantSize:
		return fmt.Errorf("edgeproto: a root-ready certificate or introduction is over %d bytes", MaxGrantSize)
	case !validRootToken(cert) || !validRootToken(intro):
		return errors.New("edgeproto: a root-ready certificate or introduction holds a byte outside base64url and the separator")
	}
	return nil
}

// SignRootReady signs cert and intro, either of them empty, with the
// signing key for the server serverID, which dialed origin and sent nonce
// as Hello.NoticeNonce. It also proves on that connection that the edge
// holds the key.
func SignRootReady(key ed25519.PrivateKey, serverID, origin string, nonce []byte, cert, intro string) ([]byte, error) {
	if err := checkRootReady(serverID, origin, nonce, cert, intro); err != nil {
		return nil, err
	}
	return ed25519.Sign(key, rootReadyMessage(serverID, origin, nonce, cert, intro)), nil
}

// VerifyRootReady checks that the signing key key signed cert and intro
// for the server serverID, which dialed origin and drew nonce for this
// handshake.
func VerifyRootReady(key ed25519.PublicKey, serverID, origin string, nonce []byte, cert, intro string, signature []byte) error {
	if !ValidEdgeKey(key) {
		return errors.New("edgeproto: the edge key is not an Ed25519 public key, or is of small order")
	}
	if err := checkRootReady(serverID, origin, nonce, cert, intro); err != nil {
		return err
	}
	if !ed25519.Verify(key, rootReadyMessage(serverID, origin, nonce, cert, intro), signature) {
		return errors.New("edgeproto: the certificate and introduction are not signed by the edge key for this server, address and nonce")
	}
	return nil
}
