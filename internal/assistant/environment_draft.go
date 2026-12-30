//go:build linux

package assistant

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
)

type environmentSource struct{ approvals environmentRecords }

func (environmentSource) AuthorizePrevious(context.Context, *sql.Tx, draft.Request) error {
	return ErrInstallDenied
}

func (op environmentOperation) edit() draft.Request {
	return draft.Request{Version: 1, Owner: draft.Owner{Cluster: op.Cluster, Team: op.Team, Member: string(op.Member)},
		Session: op.Session, Draft: op.Draft, Operation: op.ID, ControllerRevision: op.ControllerRevision,
		MembershipRevision: op.MembershipRevision, AuthorizationRevision: op.PermissionRevision,
		Scope: "edit", Action: "edit", ArgumentDigest: op.ArgumentDigest, Expected: op.Generation, Expires: op.Expires}
}

func (s environmentSource) approved(ctx context.Context, tx *sql.Tx, r draft.Request) (environmentOperation, error) {
	op, err := s.approvals.load(ctx, tx, r.Operation, true)
	if err != nil {
		return environmentOperation{}, err
	}
	if op.edit() != r {
		return environmentOperation{}, ErrInstallDenied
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
	return s.approvals.claimInstall(ctx, tx, op, generation)
}

func (environmentSource) Snapshot(context.Context, *sql.Tx, draft.Request) (draft.Snapshot, error) {
	return draft.Snapshot{}, ErrInstallDenied
}

// applyInstall reserves an edit only. The caller rolls back on any error.
// A replayed editing receipt says nothing about eventual publication.
func (op environmentOperation) applyInstall(ctx context.Context, tx *sql.Tx, store *draft.Store, caller domain.MemberID) (draft.Result, error) {
	if caller != op.Member || op.validate(true, time.Now()) != nil {
		return draft.Result{}, ErrInstallDenied
	}
	r := op.edit()
	out, err := store.ApplyTx(ctx, tx, r)
	if err != nil {
		return draft.Result{}, err
	}
	if out.Version != 1 || out.Owner != r.Owner || out.Operation != op.ID || out.Draft != op.Draft || out.Digest != "" || out.Total != 0 {
		return draft.Result{}, ErrInstallDenied
	}
	switch out.Status {
	case "editing":
		if out.Generation != op.Generation+1 || out.Failure != "" {
			return draft.Result{}, ErrInstallDenied
		}
	case "failed":
		if out.Generation != op.Generation || (out.Failure != "busy" && out.Failure != "missing" && out.Failure != "stale") {
			return draft.Result{}, ErrInstallDenied
		}
		// A refused edit never enqueues a job. Save its result in the
		// transaction that records the draft receipt.
		terms, marshalErr := json.Marshal(op)
		if marshalErr != nil {
			return draft.Result{}, marshalErr
		}
		var id string
		err = tx.QueryRowContext(ctx, `UPDATE install_cards SET failure=?
 WHERE id=? AND terms=? AND decision=1 AND claimed=0 AND revoked=0
 AND (failure='' OR failure=?) RETURNING id`, out.Failure, op.ID, terms, out.Failure).Scan(&id)
		if err != nil {
			return draft.Result{}, err
		}
	default:
		return draft.Result{}, ErrInstallDenied
	}
	return out, nil
}

func (op environmentOperation) reservation() draftterminal.Edit {
	return draftterminal.Edit{Owner: op.edit().Owner, Draft: op.Draft, Operation: op.ID, Generation: op.Generation + 1}
}

// The decision authorized one queued edit. Recheck the claim and its
// original receipt in the journal or completion transaction. The turn and
// decision window can end while the worker is running.
func claimedEdit(ctx context.Context, tx *sql.Tx, edit draftterminal.Edit, interrupt bool) (environmentOperation, error) {
	var raw, request, result []byte
	var created int64
	err := tx.QueryRowContext(ctx, `SELECT payload,created_ns,request,o.result FROM install_jobs j
 JOIN install_cards USING(id) JOIN draft_operations o ON o.operation=j.id
 WHERE id=? AND generation=? AND claimed=1 AND decision=1 AND (revoked=0 OR ?) AND failure='' AND terms=payload`,
		edit.Operation, edit.Generation, interrupt).Scan(&raw, &created, &request, &result)
	if err != nil {
		return environmentOperation{}, err
	}
	var op environmentOperation
	var original draft.Request
	var reserved draft.Result
	editing := draft.Result{Version: 1, Owner: edit.Owner, Draft: edit.Draft, Operation: edit.Operation, Generation: edit.Generation, Status: "editing"}
	if json.Unmarshal(raw, &op) != nil || op.reservation() != edit ||
		json.Unmarshal(request, &original) != nil || original != op.edit() ||
		json.Unmarshal(result, &reserved) != nil || reserved != editing {
		return environmentOperation{}, ErrInstallDenied
	}
	card, err := op.confirmation(true, time.Unix(0, created))
	if err != nil || string(card.Params) != string(raw) {
		return environmentOperation{}, ErrInstallDenied
	}
	return op, nil
}

func (s environmentSource) committedEdit(ctx context.Context, tx *sql.Tx, edit draftterminal.Edit) (environmentOperation, error) {
	op, err := claimedEdit(ctx, tx, edit, false)
	if err != nil {
		return environmentOperation{}, err
	}
	live, err := s.approvals.current(ctx, tx, op.Member)
	if err != nil {
		return environmentOperation{}, err
	}
	if !live.Granted || live.InstallAuthority != op.InstallAuthority || live.OutsideRead {
		return environmentOperation{}, ErrInstallDenied
	}
	return op, nil
}

// finishInstall requires a server store that authorizes the exact completion
// operation, evidence and deadline. Roll back tx on any error.
func (s environmentSource) finishInstall(ctx context.Context, tx *sql.Tx, store *draft.Store, edit draftterminal.Edit, r draft.Request) (draft.Result, error) {
	op, err := s.committedEdit(ctx, tx, edit)
	if err != nil {
		return draft.Result{}, err
	}
	want := op.edit()
	want.Operation, want.Action, want.ArgumentDigest, want.Expires = r.Operation, r.Action, r.ArgumentDigest, r.Expires
	want.Expected++
	if r != want || r.Operation == edit.Operation || (r.Action != "finish" && r.Action != "interrupt") {
		return draft.Result{}, ErrInstallDenied
	}
	receipt, err := store.ApplyTx(ctx, tx, r)
	if err != nil {
		return draft.Result{}, err
	}
	if receipt.Version != 1 || receipt.Owner != r.Owner || receipt.Draft != r.Draft || receipt.Operation != r.Operation || receipt.Generation != r.Expected {
		return draft.Result{}, ErrInstallDenied
	}
	out := environmentResult{Schema: 1, Operation: op, Generation: receipt.Generation, Status: receipt.Status, Failure: receipt.Failure, Digest: receipt.Digest}
	// Failed drafts retain their measurements. Only a publication counts
	// towards the member's installed bytes.
	switch {
	case r.Action == "finish" && receipt.Status == "published":
		out.UncompressedBytes = receipt.Total
	case r.Action == "finish" && receipt.Failure == "oversize" && receipt.Total > 0:
	case r.Action == "finish" && receipt.Failure == "invalid" && receipt.Total == 0:
	case r.Action == "interrupt" && receipt.Failure == "interrupted" && receipt.Total == 0:
	default:
		return draft.Result{}, ErrInstallDenied
	}
	if !receipt.Replayed {
		if err = s.approvals.completeInstall(ctx, tx, out); err != nil {
			return draft.Result{}, err
		}
	}
	stored, err := s.approvals.outcome(ctx, tx, op.Member, op)
	if err != nil {
		return draft.Result{}, err
	}
	if stored != out {
		return draft.Result{}, ErrInstallDenied
	}
	return receipt, nil
}
