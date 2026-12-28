// Package provisiontest issues provisioning files for tests, with keys
// made for the test: the programs that issue real ones are not in this
// repository.
package provisiontest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/provision"
)

// Issuer is an operator: a root key, whose public half is the anchor, and
// the identity key it certifies as number 1.
type Issuer struct {
	Operator, CellID, TeamID string
	Root, Identity           ed25519.PrivateKey
}

// New returns an issuer with fresh keys.
func New(t *testing.T) *Issuer {
	t.Helper()
	_, root, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, identity, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &Issuer{Operator: "example-operator", CellID: "cell-1", TeamID: "tabcdefghijkl", Root: root, Identity: identity}
}

// Key is key's public half as a provisioning file writes it.
func Key(key ed25519.PrivateKey) string {
	return base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
}

// Anchor is the issuer's anchor.
func (i *Issuer) Anchor() ed25519.PublicKey { return i.Root.Public().(ed25519.PublicKey) }

// Certificate is the issuer's certificate of key as number seq for
// purpose, issued at now.
func (i *Issuer) Certificate(t *testing.T, key ed25519.PrivateKey, purpose string, seq uint64, now time.Time) string {
	t.Helper()
	issued := now.UTC().Truncate(time.Second)
	return Sign(t, i.Root, provision.KindKeyCertificate, provision.KeyCertificate{Version: 1, Operator: i.Operator, Purpose: purpose,
		CellID: i.CellID, Seq: seq, PublicKey: Key(key), IssuedAt: issued, NotAfter: issued.Add(provision.KeyCertificateTTL)})
}

// Statement is an owner statement for serverID and owner, issued at now
// for provision.OwnerStatementTTL.
func (i *Issuer) Statement(serverID string, owner edgeproto.Account, now time.Time) provision.OwnerStatement {
	issued := now.UTC().Truncate(time.Second)
	return provision.OwnerStatement{Version: 1, Operator: i.Operator, CellID: i.CellID, TeamID: i.TeamID, ServerID: serverID,
		Owner: edgeproto.AccountPrincipal(owner), StatementID: statementID(), IssuedAt: issued, NotAfter: issued.Add(provision.OwnerStatementTTL)}
}

func statementID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never returns an error.
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:]))
}

// File is a provisioning file that makes owner the first owner of
// serverID, issued at now.
func (i *Issuer) File(t *testing.T, serverID string, owner edgeproto.Account, now time.Time) provision.File {
	t.Helper()
	return i.FileOf(t, i.Statement(serverID, owner, now), now)
}

// FileOf is a provisioning file carrying st, with the identity key's
// certificate issued at now.
func (i *Issuer) FileOf(t *testing.T, st provision.OwnerStatement, now time.Time) provision.File {
	t.Helper()
	return provision.File{Version: 1, Operator: i.Operator, CellID: i.CellID, TeamID: i.TeamID, Anchor: Key(i.Root),
		KeyCertificates: []string{i.Certificate(t, i.Identity, provision.PurposeIdentity, 1, now)},
		OwnerStatement:  Sign(t, i.Identity, provision.KindOwnerStatement, st)}
}

// Sign signs payload as a document of kind.
func Sign(t *testing.T, key ed25519.PrivateKey, kind string, payload any) string {
	t.Helper()
	token, err := provision.Sign(key, kind, payload)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// Write writes f to path, mode 0600, replacing what is there.
func Write(t *testing.T, path string, f provision.File) {
	t.Helper()
	data, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
