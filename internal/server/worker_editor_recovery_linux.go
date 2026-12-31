package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// Interruption closes the approval. Read its original job alongside the
// removal receipt and the exact point still held by the draft journal.
func (i *installations) recoveryEditor(ctx context.Context, tx *sql.Tx, src workerrecovery.Session, operation string) (assistant.InstallJob, EditorStop, error) {
	var raw []byte
	if err := tx.QueryRowContext(ctx, "SELECT job FROM install_editors WHERE operation=?", operation).Scan(&raw); err != nil {
		return assistant.InstallJob{}, EditorStop{}, err
	}
	var job assistant.InstallJob
	if json.Unmarshal(raw, &job) != nil || job.Edit.Operation != operation || job.Edit.Team != i.team || job.Edit.Cluster != i.cluster {
		return assistant.InstallJob{}, EditorStop{}, errInstallScope
	}
	stop, err := InspectEditorStop(ctx, tx, job.Edit)
	if err != nil {
		return assistant.InstallJob{}, EditorStop{}, err
	}
	if editorReservationSource(stop.Reservation) != src {
		return assistant.InstallJob{}, EditorStop{}, errInstallScope
	}
	return job, stop, nil
}

// ReserveRecoveryEditor holds the next generation on another worker.
// The caller grants this destination separately before the journal claim.
func (s *Server) ReserveRecoveryEditor(ctx context.Context, job assistant.InstallJob, src workerrecovery.Session) (workerrecovery.Target, error) {
	var none workerrecovery.Target
	i := s.installs
	if i == nil || i.db == nil {
		return none, errInstallScope
	}
	tx, err := i.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return none, err
	}
	defer func() { _ = tx.Rollback() }()
	stored, _, err := i.recoveryEditor(ctx, tx, src, job.Edit.Operation)
	if err != nil {
		return none, err
	}
	if stored != job {
		return none, errInstallScope
	}
	if err = tx.Commit(); err != nil {
		return none, err
	}
	r, err := s.holdEditor(ctx, job, src.Generation+1)
	if err != nil {
		return none, err
	}
	if r.Worker == src.Worker {
		return none, errInstallScope
	}
	return workerrecovery.Target{Source: src, Worker: r.Worker, Generation: r.Request.Generation}, nil
}

// The stream repeats this check before sending the disk and committing it.
// Each check needs a fresh snapshot of the grant, claim and stopped editor.
func (i *installations) claimedEditor(ctx context.Context, dst workerrecovery.Target, point artifact.Point) (assistant.InstallJob, error) {
	var none assistant.InstallJob
	if dst.Worker == "" || dst.Worker == dst.Source.Worker || dst.Generation != dst.Source.Generation+1 {
		return none, errInstallScope
	}
	tx, err := i.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return none, err
	}
	defer func() { _ = tx.Rollback() }()
	var raw []byte
	if err = tx.QueryRowContext(ctx, "SELECT transfer FROM draft_claims WHERE cluster=? AND team=? AND run=? AND generation=?", i.cluster, i.team, dst.Source.Run, dst.Generation).Scan(&raw); err != nil {
		return none, err
	}
	var t draftterminal.Transfer
	if json.Unmarshal(raw, &t) != nil || t.Version != 1 || t.Target != dst || t.Point != point {
		return none, errInstallScope
	}
	job, stop, err := i.recoveryEditor(ctx, tx, dst.Source, t.Operation)
	if err != nil {
		return none, err
	}
	if t.Edit != editorEdit(job.Edit) || stop.Point != point {
		return none, errInstallScope
	}
	sequence, target, err := i.current(ctx, tx, job.Edit, t)
	if err != nil {
		return none, err
	}
	if sequence != stop.Sequence || target != dst {
		return none, errInstallScope
	}
	return job, tx.Commit()
}

// StageEditor installs the claimed draft on the held worker without
// issuing a create or a boot.
func (s *Server) StageEditor(ctx context.Context, dst workerrecovery.Target, disks workerrecovery.Restore) error {
	w, err := s.editorWorkers()
	if err != nil {
		return err
	}
	if disks.CheckoutBlocks != (artifact.Digest{}) {
		return errInstallScope
	}
	job, err := s.installs.claimedEditor(ctx, dst, disks.Point)
	if err != nil {
		return err
	}
	r, err := w.editorReservation(job, dst.Generation)
	if err != nil {
		return err
	}
	if r.Worker != dst.Worker || r.Create.State != "" {
		return errInstallScope
	}
	order, reserved, err := w.staging(dst.Source.Run, r)
	if err != nil {
		return err
	}
	check := func(ctx context.Context) error {
		if err := reserved(ctx); err != nil {
			return err
		}
		held, err := w.editorReservation(job, dst.Generation)
		if err != nil {
			return err
		}
		if held != r || !held.Request.EndBy.After(time.Now()) {
			return errInstallScope
		}
		again, err := s.installs.claimedEditor(ctx, dst, disks.Point)
		if err != nil {
			return err
		}
		if again != job {
			return errInstallScope
		}
		return nil
	}
	stage := sshd.Replacement{Links: w.control.Links, Scope: w.scope, Order: order, Dst: dst, Create: r.Request.CreateID, Check: check}
	return stage.StageDraft(ctx, &disks)
}
