package assistant

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// ObserveInstallTurn supplies the conversation evidence in the grant's
// transaction. An approved edit can outlive the turn that requested it.
func (s *Service) ObserveInstallTurn(ctx context.Context, tx *sql.Tx, member domain.MemberID, a *InstallAccess) error {
	if a == nil {
		return ErrInstallDenied
	}
	a.TrustedTurn, a.Turn, a.Door, a.OutsideRead = false, "", "", false
	if s == nil || !s.cfg.Sandbox || tx == nil || member == "" || a.Member != member {
		return ErrInstallDenied
	}
	var storedRead, hasSession bool
	var level contextlevel.Level
	err := tx.QueryRowContext(ctx, `SELECT s.outside_read, s.harness_session_id <> '', COALESCE(c.level, ?)
 FROM assistant_sessions s LEFT JOIN assistant_contexts c ON c.member_id=s.member_id
 AND c.generation=s.generation AND c.kind='conversation' AND c.ended_at IS NULL
 WHERE s.member_id=?`, contextlevel.Outside, member).Scan(&storedRead, &hasSession, &level)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("assistant: read install conversation: %w", err)
	}
	m := s.member(member)
	m.mu.Lock()
	defer m.mu.Unlock()
	resumed := hasSession && s.cfg.Access && m.fresh != m.conv
	outside := hasSession && s.cfg.Contexts != nil && s.cfg.Levels != nil && (!level.Valid() || level == contextlevel.Outside)
	a.OutsideRead = storedRead || m.read == m.conv || resumed || outside
	if !a.OutsideRead && hasSession && m.trustedInstallTurnLocked() {
		a.TrustedTurn, a.Turn, a.Door = true, m.running, m.origin.Door
	}
	return nil
}
