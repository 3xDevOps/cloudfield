// Package limitsv1 reads signed team limits. The caller supplies the trusted
// key and decides which sequence to retain across deliveries and restarts.
package limitsv1

import (
	"crypto/ed25519"
	"errors"
	"regexp"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const Version = 1

// Limits holds independent ceilings. An absent field leaves that quantity
// uncapped by the document.
type Limits struct {
	AwakeSessions int   `json:"awake_sessions,omitempty"`
	VCPUs         int   `json:"vcpus,omitempty"`
	MemoryBytes   int64 `json:"memory_bytes,omitempty"`
	DiskBytes     int64 `json:"disk_bytes,omitempty"`
}

type Hold struct {
	ReasonCode string `json:"reason_code"`
}

type Document struct {
	Version   int         `json:"version"`
	MinReader int         `json:"min_reader"`
	Operator  string      `json:"operator"`
	TeamID    string      `json:"team_id"`
	Seq       uint64      `json:"seq"`
	IssuedAt  signed.Time `json:"issued_at"`
	NotAfter  signed.Time `json:"not_after"`
	Limits    Limits      `json:"limits"`
	Hold      *Hold       `json:"hold,omitempty"`
}

var teamID = regexp.MustCompile(`^t[a-z2-7]{12}$`)
var reason = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// Verify authenticates even a stale document so a reader can restore the
// last accepted state. Refuse stale replacements. If MinReader exceeds
// Version, block new starts without stopping existing sessions.
func Verify(key ed25519.PublicKey, operator, team, token string, now time.Time) (Document, error) {
	payload, err := signed.Open(token, signed.Limits, key)
	if err != nil {
		return Document{}, err
	}
	var d Document
	if err = signed.Decode(payload, &d); err != nil {
		return Document{}, err
	}
	switch {
	case operator == "" || d.Operator != operator || !teamID.MatchString(team) || d.TeamID != team:
		return Document{}, errors.New("limits document for another operator or team")
	case d.Version != Version || d.MinReader < 1 || d.Seq == 0:
		return Document{}, errors.New("invalid limits document version, minimum reader or sequence")
	case d.IssuedAt.IsZero() || !d.NotAfter.After(d.IssuedAt.Time) || d.NotAfter.Sub(d.IssuedAt.Time) > 24*time.Hour:
		return Document{}, errors.New("invalid limits document lifetime")
	case d.IssuedAt.After(now.Add(signed.ClockTolerance)):
		return Document{}, errors.New("limits document is not valid yet")
	case d.Limits.AwakeSessions < 0 || d.Limits.VCPUs < 0 || d.Limits.MemoryBytes < 0 || d.Limits.DiskBytes < 0:
		return Document{}, errors.New("negative quantity in limits document")
	case d.Hold != nil && !reason.MatchString(d.Hold.ReasonCode):
		return Document{}, errors.New("limits hold needs a reason code")
	}
	return d, nil
}

func (d Document) Stale(now time.Time) bool {
	return now.After(d.NotAfter.Add(signed.ClockTolerance))
}
