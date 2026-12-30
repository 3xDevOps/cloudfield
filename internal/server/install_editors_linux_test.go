package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

type editorSite struct {
	s                            *Server
	job                          assistant.InstallJob
	route                        EditorRoute
	point                        artifact.Point
	target                       workerrecovery.Target
	stale, lose, checkpoint      bool
	holds, runs, removes, stages int
}

func makeEditor(t *testing.T, clean bool) (*editorSite, draftterminal.Edit) {
	t.Helper()
	s, e, job := newApprovedEditor(t)
	return attachEditor(t, s, job, clean), e
}

func attachEditor(t *testing.T, s *Server, job assistant.InstallJob, clean bool) *editorSite {
	t.Helper()
	w := &editorSite{s: s, job: job}
	w.route = EditorRoute{WorkerCreate: WorkerCreate{Worker: "one", OrderRef: "order", Session: job.Edit.Session, Generation: 7, CreateID: "create"}, Wake: 4}
	w.target = workerrecovery.Target{Source: editorSource(job.Edit, w.route), Worker: "two", Generation: 8}
	w.point = artifact.Point{Capture: artifact.Capture{Run: domain.RunID(job.Edit.Session), Generation: 7, Wake: 4, At: time.Now().UTC(), Clean: clean}, Size: 4, Disk: sha256.Sum256([]byte("disk"))}
	s.installs.bindEditors(w, t.TempDir())
	return w
}

func (w *editorSite) ReserveEditor(_ context.Context, job assistant.InstallJob) (EditorRoute, error) {
	if job != w.job {
		return EditorRoute{}, errInstallScope
	}
	w.holds++
	return w.route, nil
}
func (w *editorSite) CheckEditor(_ context.Context, tx *sql.Tx, job assistant.InstallJob, r EditorRoute, x draftterminal.Transfer) (int64, error) {
	if tx == nil || job != w.job || r != w.route || w.stale {
		return 0, errInstallScope
	}
	if x == (draftterminal.Transfer{}) {
		return 0, nil
	}
	p := x.Point
	p.Manifest = artifact.Digest{}
	if p != w.point || x.Target.Worker != "" && x.Target != w.target {
		return 0, errInstallScope
	}
	return 5, nil
}
func (w *editorSite) RunEditor(ctx context.Context, job assistant.InstallJob, r EditorRoute) (artifact.Point, io.ReadCloser, error) {
	tx, err := w.s.installs.db.BeginTx(ctx, nil)
	if err != nil {
		return artifact.Point{}, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err = w.s.installs.checkEditorRoute(ctx, tx, job, r); err != nil {
		return artifact.Point{}, nil, err
	}
	if w.checkpoint {
		w.route.Wake++
		w.point.Wake = w.route.Wake
		raw, err := json.Marshal(w.route)
		if err != nil {
			return artifact.Point{}, nil, err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE install_editors SET route=? WHERE operation=?", raw, job.Edit.Operation); err != nil {
			return artifact.Point{}, nil, err
		}
		if err = tx.Commit(); err != nil {
			return artifact.Point{}, nil, err
		}
	}
	w.runs++
	return w.point, io.NopCloser(strings.NewReader("disk")), nil
}

func (w *editorSite) RemoveEditor(ctx context.Context, job assistant.InstallJob, r EditorRoute) error {
	tx, err := w.s.installs.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	got, err := RetainedEditor(ctx, tx, job.Edit)
	if err != nil || got != r || r.Sequence != 5 || r.Point.Manifest == (artifact.Digest{}) {
		return errInstallScope
	}
	w.removes++
	if w.lose {
		return io.ErrUnexpectedEOF
	}
	return nil
}
func (w *editorSite) ReserveRecoveryEditor(_ context.Context, job assistant.InstallJob, src workerrecovery.Session) (workerrecovery.Target, error) {
	if job != w.job || src != w.target.Source {
		return workerrecovery.Target{}, errInstallScope
	}
	return w.target, nil
}
func (w *editorSite) StageEditor(_ context.Context, target workerrecovery.Target, restore workerrecovery.Restore) error {
	raw, err := io.ReadAll(restore.State)
	if err != nil || w.target != target || string(raw) != "disk" {
		return errInstallScope
	}
	w.stages++
	return nil
}

func TestEditorReconcile(t *testing.T) {
	ctx := t.Context()
	w, e := makeEditor(t, true)
	s := w.s
	w.stale = true
	if s.RunInstallEditors(ctx) == nil || w.runs != 0 {
		t.Fatal("dispatched stale edit")
	}
	w.stale = false
	w.checkpoint = true
	w.lose = true
	if err := s.RunInstallEditors(ctx); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal("expected lost reply", err)
	}
	w.lose = false
	for range 2 {
		if err := s.RunInstallEditors(ctx); err != nil {
			t.Fatal("reconcile", err)
		}
	}
	if w.holds != 2 || w.runs != 1 || w.removes != 2 {
		t.Fatalf("holds %d runs %d removals %d", w.holds, w.runs, w.removes)
	}
	r := w.job.Edit
	r.Action, r.Operation, r.Expected = "finish", "complete", e.Generation
	if _, _, _, _, err := s.InstallApproval(ctx, e); err == nil {
		t.Fatal("missing completion")
	}
	if err := s.GrantInstallCompletion(ctx, e, r, []string{"HOME=/opt", "HOME=/bin"}, ""); err == nil {
		t.Fatal("duplicate defaults")
	}
	if err := s.GrantInstallCompletion(ctx, e, r, []string{}, "/opt"); err != nil {
		t.Fatal(err)
	}
	if j, got, env, dir, err := s.InstallApproval(ctx, e); err != nil || got != r || j != w.job || env == nil || len(env) != 0 || dir != "/opt" {
		t.Fatal("approval", err)
	}
	if err := s.RevokeInstallGrant(ctx, "finish", e.Operation, r.AuthorizationRevision); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := s.InstallApproval(ctx, e); err == nil {
		t.Fatal("approval after revocation")
	}
	if err := s.GrantInstallCompletion(ctx, e, r, []string{}, "/opt"); err == nil {
		t.Fatal("retired revision")
	}
}

func TestEditorRecovery(t *testing.T) {
	ctx := t.Context()
	w, e := makeEditor(t, false)
	s := w.s
	if err := s.RunInstallEditors(ctx); err != nil {
		t.Fatal(err)
	}
	r := w.job.Edit
	r.Action, r.Operation, r.Expected = "finish", "complete", e.Generation
	if err := s.GrantInstallCompletion(ctx, e, r, []string{}, ""); err == nil {
		t.Fatal("published partial")
	}
	r.Action, r.Operation = "interrupt", "stopped"
	if err := s.GrantInstallCompletion(ctx, e, r, nil, ""); err != nil {
		t.Fatal(err)
	}
	live := false
	s.installs.grants.Released = func(ctx context.Context, tx *sql.Tx, original, stop draft.Request) (assistant.InterruptGrant, error) {
		route, err := ReadInstallInterrupt(ctx, tx, original, stop)
		if err != nil || !live || route.WorkerCreate != w.route.WorkerCreate || route.Point.Clean || route.Sequence != 5 {
			return assistant.InterruptGrant{}, errInstallScope
		}
		return assistant.InterruptGrant{Request: stop, EditorReleased: true, WriterGeneration: stop.ControllerRevision}, nil
	}
	if _, err := s.StopInstall(ctx, e); err == nil {
		t.Fatal("missing release")
	}
	if _, err := s.PrepareInstallRecovery(ctx, e); err == nil {
		t.Fatal("destination before interruption")
	}
	live = true
	if out, err := s.StopInstall(ctx, e); err != nil || out.Failure != "interrupted" {
		t.Fatal("interrupt", err)
	}
	live = false
	if _, err := s.StopInstall(ctx, e); err == nil {
		t.Fatal("unchecked replay")
	}
	live = true
	target, err := s.PrepareInstallRecovery(ctx, e)
	if err != nil || target != w.target {
		t.Fatal("recovery reservation", err)
	}
	wrong := target
	wrong.Generation++
	if s.StageInstall(ctx, e, wrong) == nil {
		t.Fatal("wrong destination")
	}
	// Simulate a restart after claim and before the upload.
	p, err := s.installs.publisher(ctx, e, InstallLaunchGrant{})
	if err != nil {
		t.Fatal(err)
	}
	transfer, err := p.Journal.Latest(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	transfer.Target = target
	if err = p.Journal.Claim(ctx, transfer); err != nil {
		t.Fatal(err)
	}
	if err = s.StageInstall(ctx, e, target); err != nil {
		t.Fatal("stage", err)
	}
	if s.StageInstall(ctx, e, target) == nil || w.stages != 1 {
		t.Fatal("repeated destination")
	}
	var full []byte
	if err = s.installs.db.QueryRowContext(ctx, "SELECT transfer FROM draft_claims WHERE run=?", w.job.Edit.Session).Scan(&full); err != nil {
		t.Fatal(err)
	}
	var stored draftterminal.Transfer
	if err = json.Unmarshal(full, &stored); err != nil || stored != transfer {
		t.Fatal(err)
	}
	if _, err = s.installs.db.ExecContext(ctx, "UPDATE install_editors SET staged=0 WHERE operation=?", e.Operation); err != nil {
		t.Fatal(err)
	}
	if err = s.RevokeInstallGrant(ctx, "edit", e.Member, w.job.Edit.AuthorizationRevision); err != nil {
		t.Fatal(err)
	}
	tx, err := s.installs.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, _, err = s.installs.current(ctx, tx, w.job.Edit, transfer); err == nil {
		t.Fatal("reopened retired edit")
	}
}
