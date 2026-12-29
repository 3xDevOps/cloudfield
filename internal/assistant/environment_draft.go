//go:build draftintegration

package assistant

import (
	"context"
	"database/sql"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
)

// LoadInstall reads current authority and the exact trusted, approved install,
// including after consumption. ClaimInstall must conditionally consume that
// approval and queue its pinned arguments in tx.
type environmentApprovals interface {
	LoadInstall(context.Context, *sql.Tx, string) (environmentOperation, environmentAuthority, error)
	ClaimInstall(context.Context, *sql.Tx, environmentOperation, int64) error
}

type environmentSource struct{ approvals environmentApprovals }

func (op environmentOperation) edit() draft.Request {
	return draft.Request{Version: 1, Owner: draft.Owner{Cluster: op.Cluster, Team: op.Team, Member: string(op.Member)},
		Session: op.Session, Draft: op.Draft, Operation: op.ID, ControllerRevision: op.ControllerRevision,
		MembershipRevision: op.MembershipRevision, AuthorizationRevision: op.PermissionRevision,
		Scope: "edit", Action: "edit", ArgumentDigest: op.ArgumentDigest, Expected: op.Generation, Expires: op.Expires}
}

func (s environmentSource) approved(ctx context.Context, tx *sql.Tx, r draft.Request) (environmentOperation, error) {
	op, current, err := s.approvals.LoadInstall(ctx, tx, r.Operation)
	if err != nil {
		return environmentOperation{}, err
	}
	if op.validate(true, time.Now()) != nil || current != op.environmentAuthority || op.edit() != r {
		return environmentOperation{}, errEnvironmentDenied
	}
	return op, nil
}

func (s environmentSource) Authorize(ctx context.Context, tx *sql.Tx, r draft.Request) error {
	_, err := s.approved(ctx, tx, r)
	return err
}

func (s environmentSource) Enqueue(ctx context.Context, tx *sql.Tx, r draft.Request, generation int64) error {
	op, err := s.approved(ctx, tx, r)
	if err != nil {
		return err
	}
	if generation != op.Generation+1 {
		return errEnvironmentDenied
	}
	return s.approvals.ClaimInstall(ctx, tx, op, generation)
}

func (environmentSource) Snapshot(context.Context, *sql.Tx, draft.Request) (draft.Snapshot, error) {
	return draft.Snapshot{}, errEnvironmentDenied
}

// applyInstall reserves an edit only. The caller rolls back on any error.
// A replayed editing receipt says nothing about eventual publication.
func (op environmentOperation) applyInstall(ctx context.Context, tx *sql.Tx, store *draft.Store, caller domain.MemberID) (draft.Result, error) {
	if caller != op.Member || op.validate(true, time.Now()) != nil {
		return draft.Result{}, errEnvironmentDenied
	}
	r := op.edit()
	out, err := store.ApplyTx(ctx, tx, r)
	if err != nil {
		return draft.Result{}, err
	}
	if out.Version != 1 || out.Owner != r.Owner || out.Operation != op.ID || out.Draft != op.Draft || out.Digest != "" || out.Total != 0 {
		return draft.Result{}, errEnvironmentDenied
	}
	switch out.Status {
	case "editing":
		if out.Generation != op.Generation+1 || out.Failure != "" {
			return draft.Result{}, errEnvironmentDenied
		}
	case "failed":
		if out.Generation != op.Generation || out.Failure == "" {
			return draft.Result{}, errEnvironmentDenied
		}
	default:
		return draft.Result{}, errEnvironmentDenied
	}
	return out, nil
}
