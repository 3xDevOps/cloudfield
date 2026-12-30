package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

func NewWorkerInstallController(cluster, team string, grants *InstallGrants) (*InstallController, error) {
	if cluster == "" || team == "" || grants == nil || grants.Observe == nil || grants.Images == nil || grants.Released == nil ||
		grants.FenceEditor != nil || grants.Current != nil {
		return nil, errInstallScope
	}
	return &InstallController{cluster: cluster, team: team, grants: *grants, workerEditors: true}, nil
}

type installWorkers interface {
	EditorWorkers
	editorPlacement(assistant.InstallJob) (bool, error)
	releaseEditorHold(context.Context, assistant.InstallJob) error
	ReserveRecoveryEditor(context.Context, assistant.InstallJob, workerrecovery.Session) (workerrecovery.Target, error)
}

func (i *installations) bindEditors(workers installWorkers, dir string) {
	i.editors, i.scratch = workers, dir
	i.grants.Current = i.currentEditor
}

var errEditorExpired = errors.New("editor approval expired")

func (i *installations) checkQueuedEditor(ctx context.Context, tx *sql.Tx, job assistant.InstallJob, placing bool) error {
	r := job.Edit
	var conflict bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM install_reservations WHERE operation=?)
 OR EXISTS(SELECT 1 FROM install_editors WHERE operation=? OR session=?)
 OR EXISTS(SELECT 1 FROM editor_captures WHERE operation=?)`, r.Operation, r.Operation, r.Session, r.Operation).Scan(&conflict)
	if err != nil {
		return err
	}
	if conflict {
		return errInstallScope
	}
	recorded, err := i.editors.editorPlacement(job)
	if err != nil {
		return err
	}
	if recorded != placing {
		return errInstallScope
	}
	return nil
}

func (s *Server) releaseEditorHold(ctx context.Context, job assistant.InstallJob) error {
	w, err := s.editorWorkers()
	if err != nil {
		return err
	}
	spec, err := w.editorSpec(job)
	if err != nil {
		return err
	}
	r, ok, err := w.placer.Reservation(job.Edit.Session, 1)
	if err != nil {
		return err
	}
	if !ok || job.Edit.Cluster != s.installs.cluster {
		return errInstallScope
	}
	return w.placer.ReleaseEditorHold(ctx, editorWant(job.Edit.Session, w.class, 1, r.Request.EndBy.Time), spec)
}

func (s *Server) editorPlacement(job assistant.InstallJob) (bool, error) {
	w, err := s.editorWorkers()
	if err != nil {
		return false, err
	}
	_, recorded, err := w.placer.Reservation(job.Edit.Session, 1)
	return recorded, err
}

// The placer reads this same store. Hold outside the transaction, then
// verify both the approval and the selected worker inside the final fence.
func (i *installations) holdEditor(ctx context.Context, edit draftterminal.Edit) (func(context.Context, *sql.Tx, assistant.InstallJob) error, error) {
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	job, err := i.installs.Pickup(ctx, tx, edit)
	if err != nil {
		return nil, err
	}
	if job.Edit.Expires <= time.Now().Unix() {
		if err = tx.Rollback(); err != nil {
			return nil, err
		}
		if err = i.installs.ExpireQueued(ctx, edit, i.checkQueuedEditor, i.editors.releaseEditorHold); err != nil {
			return nil, err
		}
		i.server.assistant.InstallChanged(domain.MemberID(edit.Member))
		return nil, errEditorExpired
	}
	recorded, err := i.editors.editorPlacement(job)
	if err != nil {
		return nil, err
	}
	if err = i.installs.MarkPlacing(ctx, tx, edit, recorded); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	route, err := i.editors.ReserveEditor(ctx, job)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, tx *sql.Tx, live assistant.InstallJob) error {
		if live != job {
			return errInstallScope
		}
		if err := i.recordReservation(ctx, tx, job); err != nil {
			return err
		}
		raw, err := json.Marshal(route)
		if err != nil {
			return err
		}
		work, err := json.Marshal(job)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO install_editors(operation,route,job,session,generation) VALUES(?,?,?,?,?)`,
			job.Edit.Operation, raw, work, route.Session, route.Generation)
		if err != nil {
			return err
		}
		if err = i.checkEditorRoute(ctx, tx, job, route); err != nil {
			return err
		}
		_, err = i.editors.CheckEditor(ctx, tx, job, route, draftterminal.Transfer{})
		return err
	}, nil
}

func editorSource(r draft.Request, route EditorRoute) workerrecovery.Session {
	return workerrecovery.Session{Team: r.Team, Run: domain.RunID(r.Session), Worker: route.Worker, Generation: route.Generation}
}

func editorJob(ctx context.Context, tx *sql.Tx, edit draftterminal.Edit) (assistant.InstallJob, bool, error) {
	var job assistant.InstallJob
	var raw []byte
	var removed bool
	if err := tx.QueryRowContext(ctx, "SELECT job,retained FROM install_editors WHERE operation=?", edit.Operation).Scan(&raw, &removed); err != nil {
		return job, false, err
	}
	if json.Unmarshal(raw, &job) != nil || editorEdit(job.Edit) != edit {
		return assistant.InstallJob{}, false, errInstallScope
	}
	return job, removed, nil
}

func (i *installations) currentEditor(ctx context.Context, tx *sql.Tx, r draft.Request, t draftterminal.Transfer) (int64, workerrecovery.Target, error) {
	route, err := reservedEditor(ctx, tx, r)
	if err != nil {
		return 0, workerrecovery.Target{}, err
	}
	job, removed, err := editorJob(ctx, tx, t.Edit)
	if err != nil {
		return 0, workerrecovery.Target{}, err
	}
	if job.Edit != r || t.Target.Source != editorSource(r, route) || t.Point.Wake != route.Wake {
		return 0, workerrecovery.Target{}, errInstallScope
	}
	if t.Target.Worker != "" {
		// A worker can reopen the claim after the journal transaction.
		// Recheck current authority on the stream as well.
		if err = i.installs.CheckEdit(ctx, tx, job); err != nil {
			return 0, workerrecovery.Target{}, err
		}
		var editor string
		if err = tx.QueryRowContext(ctx, `SELECT d.editor FROM drafts d JOIN install_editors e ON e.operation=?
 WHERE e.staged=0 AND d.cluster=? AND d.team=? AND d.member=? AND d.draft=? AND d.generation=?`, r.Operation, r.Cluster, r.Team, r.Member, r.Draft, t.Generation).Scan(&editor); err != nil {
			return 0, workerrecovery.Target{}, err
		}
		if !removed || editor != "" || t.Target.Generation <= route.Generation {
			return 0, workerrecovery.Target{}, errInstallScope
		}
	}
	seq, err := i.editors.CheckEditor(ctx, tx, job, route, t)
	if err != nil || seq <= 0 {
		return 0, workerrecovery.Target{}, errors.Join(errInstallScope, err)
	}
	return seq, t.Target, nil
}

// RunInstallEditors reconciles one snapshot of the durable queue. Only
// the first reservation consumes the edit. A retry uses the committed
// worker and operation, including after a lost reply.
func (s *Server) RunInstallEditors(ctx context.Context) error {
	i := s.installs
	if i == nil || i.editors == nil {
		return errInstallScope
	}
	i.dispatch.Lock()
	defer i.dispatch.Unlock()
	edits, err := i.installs.Pending(ctx)
	if err != nil {
		return err
	}
	var failures error
	for _, e := range edits {
		if ctx.Err() != nil {
			return errors.Join(failures, ctx.Err())
		}
		if err = i.runEditor(ctx, e); err != nil {
			failures = errors.Join(failures, err)
		}
	}
	return failures
}

func (i *installations) runEditor(ctx context.Context, e draftterminal.Edit) error {
	var saved, done bool
	err := i.db.QueryRowContext(ctx, "SELECT stopped,retained FROM install_editors WHERE operation=?", e.Operation).Scan(&saved, &done)
	if errors.Is(err, sql.ErrNoRows) {
		_, _, err = i.reserveInstall(ctx, e)
		if errors.Is(err, errEditorExpired) {
			return nil
		}
	}
	if err != nil || done {
		return err
	}
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	job, err := i.installs.Pickup(ctx, tx, e)
	if err != nil {
		return err
	}
	route, err := reservedEditor(ctx, tx, job.Edit)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if !saved {
		point, disk, runErr := i.editors.RunEditor(ctx, job, route)
		if runErr != nil {
			return runErr
		}
		if disk == nil {
			return errInstallScope
		}
		_, err = i.retainInstall(ctx, e, editorSource(job.Edit, route), point, disk)
		if err = errors.Join(err, disk.Close()); err != nil {
			return err
		}
		if _, err = i.db.ExecContext(ctx, "UPDATE install_editors SET stopped=1 WHERE operation=?", e.Operation); err != nil {
			return err
		}
	}
	return i.removeEditor(ctx, job, route)
}

func (i *installations) removeEditor(ctx context.Context, job assistant.InstallJob, route EditorRoute) error {
	p, err := i.publisher(ctx, editorEdit(job.Edit), InstallLaunchGrant{})
	if err != nil {
		return err
	}
	defer i.objects.Hold()()
	t, err := p.Journal.Latest(ctx, editorEdit(job.Edit))
	if err != nil {
		return err
	}
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// A committed checkpoint may have advanced the wake on this create.
	live, err := reservedEditor(ctx, tx, job.Edit)
	if err != nil {
		return err
	}
	if live.WorkerCreate != route.WorkerCreate || live.Wake < route.Wake {
		return errInstallScope
	}
	if err = i.checkEditorRoute(ctx, tx, job, live); err != nil {
		return err
	}
	stopped, err := RetainedEditor(ctx, tx, job.Edit)
	if err != nil {
		return err
	}
	if stopped.Point != t.Point {
		return errInstallScope
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if err = i.editors.RemoveEditor(ctx, job, stopped); err != nil {
		return err
	}
	_, err = i.db.ExecContext(ctx, "UPDATE install_editors SET retained=1 WHERE operation=?", job.Edit.Operation)
	return err
}

func (s *Server) PrepareInstallRecovery(ctx context.Context, e draftterminal.Edit) (workerrecovery.Target, error) {
	var none workerrecovery.Target
	i := s.installs
	if i == nil || i.editors == nil {
		return none, errInstallScope
	}
	p, err := i.publisher(ctx, e, InstallLaunchGrant{})
	if err != nil {
		return none, err
	}
	t, err := p.Journal.Latest(ctx, e)
	if err != nil {
		return none, err
	}
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return none, err
	}
	defer func() { _ = tx.Rollback() }()
	job, removed, err := editorJob(ctx, tx, e)
	if err != nil {
		return none, err
	}
	var editor string
	if err = tx.QueryRowContext(ctx, `SELECT editor FROM drafts WHERE cluster=? AND team=? AND member=? AND draft=? AND generation=?`, e.Cluster, e.Team, e.Member, e.Draft, e.Generation).Scan(&editor); err != nil {
		return none, err
	}
	if !removed || editor != "" {
		return none, errInstallScope
	}
	if err = tx.Commit(); err != nil {
		return none, err
	}
	return i.editors.ReserveRecoveryEditor(ctx, job, t.Target.Source)
}

func (s *Server) StageInstall(ctx context.Context, e draftterminal.Edit, target workerrecovery.Target) error {
	i := s.installs
	if i == nil || i.editors == nil {
		return errInstallScope
	}
	i.dispatch.Lock()
	defer i.dispatch.Unlock()
	return i.stageInstall(ctx, e, target, i.scratch, i.editors.StageEditor)
}
