package assistant

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// Read a committed card and its job in one snapshot. The decision deadline
// applies to starting the install, not to reading its eventual result.
func (r environmentRecords) memberCard(ctx context.Context, db *sql.DB, actor domain.MemberID, id string) (*protocol.AssistantConfirmation, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	return r.memberCardTx(ctx, tx, actor, id)
}

func (r environmentRecords) memberCardTx(ctx context.Context, tx *sql.Tx, actor domain.MemberID, id string) (*protocol.AssistantConfirmation, error) {
	var raw []byte
	var created int64
	var decision sql.NullBool
	var claimed bool
	var failure, door string
	err := tx.QueryRowContext(ctx, "SELECT terms,created_ns,decision,claimed,failure,door FROM install_cards WHERE id=? AND revoked=0", id).Scan(&raw, &created, &decision, &claimed, &failure, &door)
	if err != nil {
		return nil, err
	}
	var op environmentOperation
	if json.Unmarshal(raw, &op) != nil || op.ID != id || actor != op.Member {
		return nil, ErrInstallDenied
	}
	card, err := op.confirmation(true, time.Unix(0, created).UTC())
	if err != nil || string(card.Params) != string(raw) || Door(door).Door != door {
		return nil, ErrInstallDenied
	}
	card.Origin = Door(door).AssistantOrigin
	if claimed {
		out, readErr := r.outcome(ctx, tx, actor, op)
		if errors.Is(readErr, errEnvironmentPending) {
			card.State = protocol.AssistantCardRunning
			return card, nil
		}
		if readErr != nil {
			return nil, readErr
		}
		if out.Status == "expired" {
			card.State = protocol.AssistantCardExpired
			return card, nil
		}
		card.State = protocol.AssistantCardFailed
		if out.Status == "published" {
			card.State = protocol.AssistantCardSucceeded
		}
		card.EnvironmentResult = &protocol.AssistantEnvironmentResult{Status: out.Status, Failure: out.Failure}
		return card, nil
	}
	live, err := r.current(ctx, tx, actor)
	if err != nil {
		return nil, err
	}
	if !live.Granted || live.InstallAuthority != op.InstallAuthority || live.OutsideRead {
		return nil, ErrInstallDenied
	}
	switch {
	case failure != "":
		if !decision.Bool || (failure != "busy" && failure != "missing" && failure != "stale") {
			return nil, ErrInstallDenied
		}
		card.State = protocol.AssistantCardFailed
		card.EnvironmentResult = &protocol.AssistantEnvironmentResult{Status: "failed", Failure: failure}
	case decision.Valid && !decision.Bool:
		card.State = protocol.AssistantCardDeclined
	case !r.now().Before(card.ExpiresAt):
		card.State = protocol.AssistantCardExpired
	default:
		if _, err = r.load(ctx, tx, id, decision.Valid); err != nil {
			return nil, err
		}
		if decision.Valid {
			card.State = protocol.AssistantCardApproved
		}
	}
	return card, nil
}
