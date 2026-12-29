package edgeproto

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Sides of a connection at a regional relay: the client's socket and the
// server's, each attached with a pass of its own side.
const (
	SideClient = "client"
	SideServer = "server"
)

const regionalPassContext = "cloudfield-edge-regional-pass-v1\x00"

// RegionalPass is the edge's signed statement that its holder may attach
// Side of the connection ConnID at the regional relay whose origin is
// Relay, written as CanonicalOrigin writes it. It names no account, device
// or key, so a regional relay learns nothing else from it. Its lifetime is
// at most GrantTTL.
type RegionalPass struct {
	Relay     string    `json:"relay"`
	ConnID    string    `json:"conn_id"`
	Side      string    `json:"side"`
	IssuedAt  time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Regional pass verification errors, beside ErrGrantMalformed and
// ErrGrantSignature. VerifyRegionalPass wraps them with detail.
var (
	ErrPassScope       = errors.New("regional pass is for another relay, connection or side")
	ErrPassExpired     = errors.New("regional pass expired")
	ErrPassNotYetValid = errors.New("regional pass is not yet valid")
)

func (p RegionalPass) validate() error {
	if _, err := Origin(p.Relay); err != nil || CanonicalOrigin(p.Relay) != p.Relay {
		return fmt.Errorf("relay %q is not a canonical origin", p.Relay)
	}
	switch {
	case !ValidConnID(p.ConnID):
		return fmt.Errorf("invalid conn id %q", p.ConnID)
	case p.Side != SideClient && p.Side != SideServer:
		return fmt.Errorf("unknown side %q", p.Side)
	case p.IssuedAt.IsZero() || !p.ExpiresAt.After(p.IssuedAt):
		return errors.New("pass must expire after it is issued")
	case p.ExpiresAt.Sub(p.IssuedAt) > GrantTTL:
		return fmt.Errorf("pass lifetime %s exceeds %s", p.ExpiresAt.Sub(p.IssuedAt), GrantTTL)
	}
	return nil
}

// SignRegionalPass signs p with the edge key, in the encoding of
// SignGrant under its own context.
func SignRegionalPass(edgeKey ed25519.PrivateKey, p RegionalPass) (string, error) {
	p.IssuedAt, p.ExpiresAt = p.IssuedAt.UTC(), p.ExpiresAt.UTC()
	if err := p.validate(); err != nil {
		return "", fmt.Errorf("edgeproto: sign regional pass: %w", err)
	}
	return signPayload(edgeKey, regionalPassContext, "regional pass", p)
}

// RegionalPassConn is the connection id signed names, read without
// checking the signature, and false when it names none: a client holds no
// edge key and needs the id only for the path it presents the pass at,
// where the relay checks it.
func RegionalPassConn(signed string) (string, bool) {
	payload, _, err := splitSigned(signed)
	var p RegionalPass
	if err != nil || json.Unmarshal(payload, &p) != nil || !ValidConnID(p.ConnID) {
		return "", false
	}
	return p.ConnID, true
}

// RegionalPassScope is what the verifier expects a pass to be for. A
// regional relay takes both sides on one path, so it leaves Side empty and
// reads the side from the pass.
type RegionalPassScope struct {
	Relay  string
	ConnID string
	Side   string
}

// VerifyRegionalPass checks signed against the edge key, then its scope
// and validity window at now, allowing ClockSkew at both ends. The
// signature is checked before the payload is parsed.
func VerifyRegionalPass(edgeKey ed25519.PublicKey, signed string, want RegionalPassScope, now time.Time) (RegionalPass, error) {
	var p RegionalPass
	if err := openPayload(edgeKey, regionalPassContext, signed, &p); err != nil {
		return RegionalPass{}, fmt.Errorf("regional pass: %w", err)
	}
	if err := p.validate(); err != nil {
		return RegionalPass{}, fmt.Errorf("%w: regional pass: %v", ErrGrantMalformed, err)
	}
	switch {
	case p.Relay != want.Relay:
		return RegionalPass{}, fmt.Errorf("%w: it names the relay %s, this is %s", ErrPassScope, p.Relay, want.Relay)
	case p.ConnID != want.ConnID:
		return RegionalPass{}, fmt.Errorf("%w: it names the connection %s, want %s", ErrPassScope, p.ConnID, want.ConnID)
	case want.Side != "" && p.Side != want.Side:
		return RegionalPass{}, fmt.Errorf("%w: it is for the %s side, want %s", ErrPassScope, p.Side, want.Side)
	case now.Before(p.IssuedAt.Add(-ClockSkew)):
		return RegionalPass{}, fmt.Errorf("%w: issued at %s, now %s; check that this host's and the edge's clocks are set", ErrPassNotYetValid,
			p.IssuedAt.Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	case now.After(p.ExpiresAt.Add(ClockSkew)):
		return RegionalPass{}, fmt.Errorf("%w: at %s, now %s", ErrPassExpired, p.ExpiresAt.Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	}
	return p, nil
}
