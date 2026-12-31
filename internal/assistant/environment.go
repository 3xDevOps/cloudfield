package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// InstallCardPrefix distinguishes one-time installs from general action cards.
const InstallCardPrefix = "install-"

// InstallAuthority identifies the editor and the live grants for one member.
type InstallAuthority struct {
	Cluster, Team, Session                                     string
	Member                                                     domain.MemberID
	ControllerRevision, MembershipRevision, PermissionRevision int64
}

type environmentOperation struct {
	InstallAuthority
	Draft, ID, Action, Package, Version, Digest, ArgumentDigest string
	Generation                                                  int64
	Expires                                                     int64
}

type environmentResult struct {
	Schema                        int64
	Operation                     environmentOperation
	Status                        string
	Generation, UncompressedBytes int64
	Digest, Failure               string
	InterruptedBy                 InstallAuthority `json:",omitzero"`
}

var (
	// ErrInstallDenied hides unavailable installs from a member's card list.
	ErrInstallDenied      = errors.New("environment operation denied")
	errEnvironmentPending = errors.New("environment outcome pending")
	environmentDigest     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	environmentArgument   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.+_-]{0,127}$`)
)

func (op environmentOperation) argumentDigest() string {
	args, _ := json.Marshal(struct {
		Package string `json:"package"`
		Version string `json:"version"`
		Digest  string `json:"digest"`
	}{op.Package, op.Version, op.Digest})
	sum := sha256.Sum256(args)
	return hex.EncodeToString(sum[:])
}

func (op environmentOperation) validate(trustedTurn bool, now time.Time) error {
	for _, id := range []string{op.Cluster, op.Team, string(op.Member), op.Session, op.Draft, op.ID} {
		if id == "" || !utf8.ValidString(id) {
			return ErrInstallDenied
		}
	}
	if !trustedTurn || now.IsZero() || op.Expires <= now.Unix() ||
		op.ControllerRevision <= 0 || op.MembershipRevision <= 0 || op.PermissionRevision <= 0 ||
		op.Generation < 0 || op.Generation == math.MaxInt64 || op.Action != "install" ||
		!environmentArgument.MatchString(op.Package) || !environmentArgument.MatchString(op.Version) {
		return ErrInstallDenied
	}
	if !environmentDigest.MatchString(op.Digest) || op.ArgumentDigest != op.argumentDigest() {
		return ErrInstallDenied
	}
	return nil
}

func (op environmentOperation) confirmation(trustedTurn bool, now time.Time) (*protocol.AssistantConfirmation, error) {
	if err := op.validate(trustedTurn, now); err != nil {
		return nil, err
	}
	params, err := json.Marshal(op)
	if err != nil {
		return nil, err
	}
	return &protocol.AssistantConfirmation{
		ID: op.ID, Method: tools.MethodInstall, Params: params,
		State: protocol.AssistantCardPending, ExpiresAt: time.Unix(op.Expires, 0), CreatedAt: now,
	}, nil
}

func (m *member) trustedInstallTurnLocked() bool {
	origin := m.origin
	return !m.removing && !m.replacing.Load() && !m.connectorShell && (m.sess == nil || !m.sess.connector) &&
		m.running != "" && m.running != flushEntry && origin.Door == Door(origin.Door).Door &&
		origin.Grant == "" && origin.Batch == "" && origin.Client == "" && origin.ConnectorID == "" && len(origin.Scopes) == 0
}

func (s *Service) environmentCard(ctx context.Context, m *member, op environmentOperation, persistent bool) (*Card, error) {
	if !persistent {
		return nil, nil
	}
	m.mu.Lock()
	origin, trusted := m.origin, m.trustedInstallTurnLocked()
	m.mu.Unlock()
	c, err := op.confirmation(trusted && m.id == op.Member && !s.outsideRead(ctx, m), time.Now())
	if err != nil {
		return nil, err
	}
	c.Origin = origin.AssistantOrigin
	return &Card{AssistantConfirmation: *c, Origin: origin}, nil
}
