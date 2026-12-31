package assistant

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
)

type InterruptGrant struct {
	Request          draft.Request
	WriterGeneration int64
	EditorReleased   bool
}

// AuthorizeInterrupt must independently establish the active writer, the
// release of the original editor, and authority for this exact interrupt.
// It runs in tx before and after the transition and on replay.
type AuthorizeInterrupt func(ctx context.Context, tx *sql.Tx, original, stop draft.Request) (InterruptGrant, error)

type installInterrupt struct {
	environmentSource
	edit      draftterminal.Edit
	authorize AuthorizeInterrupt
}

func (s installInterrupt) Authorize(ctx context.Context, tx *sql.Tx, r draft.Request) error {
	op, err := claimedEdit(ctx, tx, s.edit, true)
	if err != nil {
		return err
	}
	if r.Action != "interrupt" || r.Operation == op.ID || r.Owner != s.edit.Owner ||
		r.Session != op.Session || r.Draft != op.Draft || r.Expected != s.edit.Generation ||
		r.ControllerRevision < op.ControllerRevision {
		return ErrInstallDenied
	}
	grant, err := s.authorize(ctx, tx, op.edit(), r)
	if err != nil {
		return err
	}
	if grant.Request != r || !grant.EditorReleased || grant.WriterGeneration != r.ControllerRevision {
		return ErrInstallDenied
	}
	var editor string
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT d.editor,o.result FROM drafts d JOIN draft_operations o ON o.operation=?
 WHERE d.cluster=? AND d.team=? AND d.member=? AND d.draft=? AND d.generation=? AND d.published<d.generation`,
		r.Operation, r.Cluster, r.Team, r.Member, r.Draft, r.Expected).Scan(&editor, &raw)
	if err != nil {
		return err
	}
	if editor == op.Session && raw == nil {
		return nil
	}
	var stopped draft.Result
	if editor != "" || json.Unmarshal(raw, &stopped) != nil || stopped != interruptedReceipt(r) {
		return ErrInstallDenied
	}
	return nil
}

func interruptedReceipt(r draft.Request) draft.Result {
	return draft.Result{Version: 1, Owner: r.Owner, Operation: r.Operation, Draft: r.Draft, Generation: r.Expected, Status: "failed", Failure: "interrupted"}
}

// Interrupt releases one fenced editor without publishing. A revoked
// approval cannot authorize cleanup or prevent an independent terminal grant.
func (i *EnvironmentInstalls) Interrupt(ctx context.Context, edit draftterminal.Edit, stop draft.Request, authorize AuthorizeInterrupt) (draft.Result, error) {
	if authorize == nil || stop.Action != "interrupt" {
		return draft.Result{}, ErrInstallDenied
	}
	source := installInterrupt{environmentSource{i.records}, edit, authorize}
	store, err := draft.New(ctx, i.db, source)
	if err != nil {
		return draft.Result{}, err
	}
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return draft.Result{}, err
	}
	defer func() { _ = tx.Rollback() }()
	got, err := store.ApplyTx(ctx, tx, stop)
	if err != nil {
		return draft.Result{}, err
	}
	want := interruptedReceipt(stop)
	want.Replayed = got.Replayed
	if got != want {
		return draft.Result{}, ErrInstallDenied
	}
	op, err := claimedEdit(ctx, tx, edit, true)
	if err != nil {
		return draft.Result{}, err
	}
	current := op.InstallAuthority
	current.ControllerRevision, current.MembershipRevision, current.PermissionRevision = stop.ControllerRevision, stop.MembershipRevision, stop.AuthorizationRevision
	out := environmentResult{Schema: 1, Operation: op, Generation: edit.Generation, Status: got.Status, Failure: got.Failure, InterruptedBy: current}
	if !got.Replayed {
		if err = i.records.completeInstall(ctx, tx, out); err != nil {
			return draft.Result{}, err
		}
	}
	var raw []byte
	if err = tx.QueryRowContext(ctx, "SELECT result FROM install_jobs WHERE id=? AND generation=?", edit.Operation, edit.Generation).Scan(&raw); err != nil {
		return draft.Result{}, err
	}
	var stored environmentResult
	if json.Unmarshal(raw, &stored) != nil || stored != out || stop.Expires <= time.Now().Unix() {
		return draft.Result{}, ErrInstallDenied
	}
	if err = tx.Commit(); err != nil {
		return draft.Result{}, err
	}
	return got, nil
}
