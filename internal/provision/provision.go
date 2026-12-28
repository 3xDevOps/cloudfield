// Package provision reads the provisioning file a program writes for a
// server it made, and checks the signed owner statement in it: who the
// server's first owner is. docs/edge.md#a-server-a-program-made describes
// the flow.
package provision

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// Document kinds, as open signs and checks them.
const (
	KindKeyCertificate = "key-certificate"
	KindOwnerStatement = "owner-statement"
)

// PurposeIdentity is the purpose of the key that signs owner statements,
// PurposeLimits of the key that signs limits documents.
const (
	PurposeIdentity = "identity"
	PurposeLimits   = "limits"
)

const (
	// OwnerStatementTTL is the longest life of an owner statement.
	OwnerStatementTTL = 10 * time.Minute
	// KeyCertificateTTL is the longest life of a key certificate.
	KeyCertificateTTL = 90 * 24 * time.Hour
	// ClockSkew is the tolerance applied to both ends of a life.
	ClockSkew = 30 * time.Second

	version      = 1
	maxFileSize  = 256 << 10
	maxScopeText = 64
)

// ErrExpired is a certificate or statement outside its life; ErrScope one
// that names another operator, cell, team, server or purpose than the one
// it was checked for.
var (
	ErrExpired = errors.New("outside its validity window")
	ErrScope   = errors.New("issued for another scope")
)

// File is the provisioning file: JSON, written once by the program that
// made the server, before the server first starts. Anchor is the
// operator's root public key, unpadded base64url. KeyCertificates are the
// anchor's signed certificates of the keys that sign for it;
// OwnerStatement is signed by the certified identity key. A reader
// ignores members it does not know.
type File struct {
	Version         int      `json:"version"`
	Operator        string   `json:"operator"`
	CellID          string   `json:"cell_id"`
	TeamID          string   `json:"team_id"`
	Anchor          string   `json:"anchor"`
	KeyCertificates []string `json:"key_certificates"`
	OwnerStatement  string   `json:"owner_statement"`
	// LimitsDocument is the team's first signed limits document, for the
	// limits lookup.
	LimitsDocument string `json:"limits_document,omitempty"`
}

// KeyCertificate is the anchor's statement that PublicKey, unpadded
// base64url, is key number Seq for Purpose in cell CellID.
type KeyCertificate struct {
	Version   int       `json:"version"`
	Operator  string    `json:"operator"`
	Purpose   string    `json:"purpose"`
	CellID    string    `json:"cell_id"`
	Seq       uint64    `json:"seq"`
	PublicKey string    `json:"public_key"`
	IssuedAt  time.Time `json:"issued_at"`
	NotAfter  time.Time `json:"not_after"`
}

// OwnerStatement is the identity key's statement that the first owner of
// team TeamID, on the server ServerID, is the account Owner. It is good
// once: a server takes its first owner only while it has no member, and
// records the statement it used.
type OwnerStatement struct {
	Version     int                 `json:"version"`
	Operator    string              `json:"operator"`
	CellID      string              `json:"cell_id"`
	TeamID      string              `json:"team_id"`
	ServerID    string              `json:"server_id"`
	Owner       edgeproto.Principal `json:"owner"`
	StatementID string              `json:"statement_id"`
	IssuedAt    time.Time           `json:"issued_at"`
	NotAfter    time.Time           `json:"not_after"`
}

// Read reads the provisioning file at path. The file names who owns the
// server, so it is refused unless it is a regular file that only root or
// the server's own user can write.
func Read(path string) (File, error) {
	f, err := openFile(path)
	if err != nil {
		return File{}, err
	}
	defer func() { _ = f.Close() }()
	var file File
	if err = json.NewDecoder(f).Decode(&file); err != nil {
		return File{}, fmt.Errorf("provision: parse %s: %w", path, err)
	}
	return file, nil
}

// ReadOrder returns the file and the lowercase SHA-256 digest of the
// exact bytes parsed. A receipt must cover one complete JSON document.
func ReadOrder(path string) (File, string, error) {
	f, err := openFile(path)
	if err != nil {
		return File{}, "", err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return File{}, "", err
	}
	if len(data) > maxFileSize {
		return File{}, "", errors.New("provision: order exceeds size limit")
	}
	var file File
	if err = json.Unmarshal(data, &file); err != nil {
		return File{}, "", err
	}
	return file, fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func openFile(path string) (_ *os.File, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("provision: %w", err)
	}
	defer func() {
		if err != nil {
			_ = f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("provision: %w", err)
	}
	st := info.Sys().(*syscall.Stat_t)
	switch {
	case !info.Mode().IsRegular():
		return nil, fmt.Errorf("provision: %s is not a regular file", path)
	case info.Mode().Perm()&0o022 != 0:
		return nil, fmt.Errorf("provision: %s has mode %04o, writable by its group or by others; run: chmod 0600 %s", path, info.Mode().Perm(), path)
	case st.Uid != 0 && int(st.Uid) != os.Geteuid():
		return nil, fmt.Errorf("provision: %s is owned by user %d, not by root or the server's user %d", path, st.Uid, os.Geteuid())
	case info.Size() > maxFileSize:
		return nil, fmt.Errorf("provision: %s is %d bytes, limit %d", path, info.Size(), maxFileSize)
	}
	return f, nil
}

// FirstOwner checks the file's owner statement for the server serverID at
// now, under the file's own anchor, and returns it.
func (f File) FirstOwner(serverID string, now time.Time) (OwnerStatement, error) {
	anchor, err := ParseKey(f.Anchor)
	if err != nil {
		return OwnerStatement{}, fmt.Errorf("provision: anchor: %w", err)
	}
	s, err := f.Verify(anchor, now)
	if err != nil {
		return OwnerStatement{}, err
	}
	if s.ServerID != serverID {
		return OwnerStatement{}, fmt.Errorf("%w: owner statement is for server %s, this server is %s", ErrScope, s.ServerID, serverID)
	}
	return s, nil
}

// Verify checks the file's owner statement at now and returns it: anchor
// certifies an identity key for the file's operator and cell, and that
// key signed a statement, inside its life, for the file's operator, cell
// and team. The caller checks the server the statement names.
func (f File) Verify(anchor ed25519.PublicKey, now time.Time) (OwnerStatement, error) {
	switch {
	case f.Version != version:
		return OwnerStatement{}, fmt.Errorf("provision: provisioning file has version %d, this build reads version %d", f.Version, version)
	case !scopeText(f.Operator) || !scopeText(f.CellID) || !scopeText(f.TeamID):
		return OwnerStatement{}, errors.New("provision: provisioning file needs operator, cell_id and team_id, each 1 to 64 printable characters")
	case f.OwnerStatement == "":
		return OwnerStatement{}, errors.New("provision: provisioning file has no owner_statement")
	}
	key, err := f.Key(anchor, PurposeIdentity, now)
	if err != nil {
		return OwnerStatement{}, err
	}
	var s OwnerStatement
	if err = open(key, KindOwnerStatement, f.OwnerStatement, &s); err != nil {
		return OwnerStatement{}, err
	}
	switch {
	case s.Version != version:
		return OwnerStatement{}, fmt.Errorf("%w: owner statement has version %d, this build reads version %d", ErrMalformed, s.Version, version)
	case s.Operator != f.Operator || s.CellID != f.CellID || s.TeamID != f.TeamID:
		return OwnerStatement{}, fmt.Errorf("%w: owner statement is for operator %q, cell %q, team %q; the provisioning file names %q, %q, %q",
			ErrScope, s.Operator, s.CellID, s.TeamID, f.Operator, f.CellID, f.TeamID)
	case !edgeproto.ValidServerID(s.ServerID):
		return OwnerStatement{}, fmt.Errorf("%w: owner statement names no valid server id", ErrMalformed)
	case !edgeproto.ValidServerID(s.StatementID):
		return OwnerStatement{}, fmt.Errorf("%w: owner statement id is not 26 characters of a-z and 2-7", ErrMalformed)
	}
	if err = s.Owner.Validate(); err != nil {
		return OwnerStatement{}, fmt.Errorf("%w: owner statement: %v", ErrMalformed, err)
	}
	if err = window("owner statement "+s.StatementID, s.IssuedAt, s.NotAfter, OwnerStatementTTL, now); err != nil {
		return OwnerStatement{}, err
	}
	return s, nil
}

// Key returns the key with the highest number among the file's
// certificates of purpose. Every certificate must verify under anchor;
// one of another purpose is passed over. A certificate names the file's
// cell; one of purpose limits may name no cell, and then holds in every
// cell of the operator.
func (f File) Key(anchor ed25519.PublicKey, purpose string, now time.Time) (ed25519.PublicKey, error) {
	var best uint64
	var bestKey ed25519.PublicKey
	for _, token := range f.KeyCertificates {
		var c KeyCertificate
		if err := open(anchor, KindKeyCertificate, token, &c); err != nil {
			return nil, err
		}
		if c.Purpose != purpose {
			continue
		}
		key, err := ParseKey(c.PublicKey)
		switch {
		case c.Version != version:
			return nil, fmt.Errorf("%w: key certificate has version %d, this build reads version %d", ErrMalformed, c.Version, version)
		case c.Seq == 0:
			return nil, fmt.Errorf("%w: key certificate has no seq", ErrMalformed)
		case err != nil:
			return nil, fmt.Errorf("%w: key certificate %d: %v", ErrMalformed, c.Seq, err)
		case key.Equal(anchor):
			return nil, fmt.Errorf("%w: key certificate %d certifies the anchor itself", ErrMalformed, c.Seq)
		case c.Operator != f.Operator || c.CellID != f.CellID && (purpose != PurposeLimits || c.CellID != ""):
			return nil, fmt.Errorf("%w: key certificate %d is for operator %q, cell %q; the provisioning file names %q, %q",
				ErrScope, c.Seq, c.Operator, c.CellID, f.Operator, f.CellID)
		}
		if err = window(fmt.Sprintf("key certificate %d", c.Seq), c.IssuedAt, c.NotAfter, KeyCertificateTTL, now); err != nil {
			return nil, err
		}
		if c.Seq > best {
			best, bestKey = c.Seq, key
		}
	}
	if bestKey == nil {
		return nil, fmt.Errorf("%w: the provisioning file has no key certificate of purpose %q", ErrScope, purpose)
	}
	return bestKey, nil
}

// window checks the life of what at now: whole seconds of UTC, at most ttl
// long, with ClockSkew allowed at both ends. A time written with an
// offset other than zero encodes back unchanged, so open passes it.
func window(what string, issued, notAfter time.Time, ttl time.Duration, now time.Time) error {
	_, issuedOffset := issued.Zone()
	_, notAfterOffset := notAfter.Zone()
	switch {
	case issued.IsZero() || issued.Nanosecond() != 0 || notAfter.Nanosecond() != 0 || !notAfter.After(issued) ||
		issuedOffset != 0 || notAfterOffset != 0:
		return fmt.Errorf("%w: %s needs issued_at and a later not_after, in UTC to the whole second", ErrMalformed, what)
	case notAfter.Sub(issued) > ttl:
		return fmt.Errorf("%w: %s lives %s, limit %s", ErrMalformed, what, notAfter.Sub(issued), ttl)
	case now.Before(issued.Add(-ClockSkew)):
		return fmt.Errorf("%w: %s is issued at %s, now %s", ErrExpired, what, issued.Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	case now.After(notAfter.Add(ClockSkew)):
		return fmt.Errorf("%w: %s expired at %s, now %s", ErrExpired, what, notAfter.Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	}
	return nil
}

// ParseKey parses an Ed25519 public key in unpadded base64url, and refuses
// one of small order.
func ParseKey(s string) (ed25519.PublicKey, error) {
	key, err := decode(s)
	if err != nil {
		return nil, fmt.Errorf("public key is not unpadded base64url: %v", err)
	}
	if !edgeproto.ValidEdgeKey(key) {
		return nil, errors.New("public key is not an Ed25519 public key, or is of small order")
	}
	return key, nil
}

func scopeText(s string) bool {
	if s == "" || len(s) > maxScopeText {
		return false
	}
	for _, c := range []byte(s) {
		if c <= ' ' || c > '~' {
			return false
		}
	}
	return true
}
