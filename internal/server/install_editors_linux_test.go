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
	"testing/synctest"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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
	placed, canRelease, released bool
	releaseCalls                 int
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
	w.holds++
	if job != w.job {
		return EditorRoute{}, errInstallScope
	}
	w.placed = true
	return w.route, nil
}
func (w *editorSite) editorPlacement(job assistant.InstallJob) (bool, error) {
	if job != w.job {
		return false, errInstallScope
	}
	return w.placed, nil
}
func (w *editorSite) releaseEditorHold(_ context.Context, job assistant.InstallJob) error {
	w.releaseCalls++
	if job != w.job || !w.placed {
		return errInstallScope
	}
	if !w.canRelease {
		return context.DeadlineExceeded
	}
	if !w.released {
		w.released = true
		if w.lose {
			return io.ErrUnexpectedEOF
		}
	}
	return nil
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
	w.runs++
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
	return w.point, io.NopCloser(strings.NewReader("disk")), nil
}

func (w *editorSite) RemoveEditor(ctx context.Context, job assistant.InstallJob, r EditorRoute) error {
	w.removes++
	tx, err := w.s.installs.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	got, err := RetainedEditor(ctx, tx, job.Edit)
	if err != nil || got != r || r.Sequence != 5 || r.Point.Manifest == (artifact.Digest{}) {
		return errInstallScope
	}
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
	w.stages++
	raw, err := io.ReadAll(restore.State)
	if err != nil || w.target != target || string(raw) != "disk" {
		return errInstallScope
	}
	return nil
}

func (w *editorSite) holdBeforeExpiry(t *testing.T, e draftterminal.Edit) {
	t.Helper()
	w.stale = true
	if err := w.s.RunInstallEditors(t.Context()); err == nil || w.holds != 1 || !w.placed {
		t.Fatal("expected a hold only", err)
	}
	w.holds, w.stale = 0, false
	w.checkExpiry(t, e, w.job.Edit.Session, true, 0)
}

func (w *editorSite) checkExpiry(t *testing.T, e draftterminal.Edit, editor string, queued bool, releases int) {
	t.Helper()
	var got string
	var marked bool
	err := w.s.installs.db.QueryRowContext(t.Context(), `SELECT editor,EXISTS(SELECT 1 FROM install_queue WHERE id=?)
 FROM drafts WHERE draft=? AND generation=? AND published=0`, e.Operation, e.Draft, e.Generation).Scan(&got, &marked)
	if err != nil || got != editor || marked != queued {
		t.Fatalf("editor %q, queued %v, error %v", got, marked, err)
	}
	if w.releaseCalls != releases || w.holds != 0 || w.runs != 0 || w.removes != 0 || w.stages != 0 {
		t.Fatalf("releases %d (want %d) holds %d runs %d removals %d stages %d", w.releaseCalls, releases, w.holds, w.runs, w.removes, w.stages)
	}
}

func TestEditorRetryAfterReleasedHoldNeedsFreshSession(t *testing.T) {
	site, edit := makeEditor(t, true)
	i := site.s.installs
	job := site.job
	site.route.Generation, site.route.Wake = 1, 1
	site.holdBeforeExpiry(t, edit)
	site.canRelease = true
	var editor InstallEditorGrant
	tx, err := i.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	err = i.readGrant(t.Context(), tx, "edit", edit.Member, &editor)
	_ = tx.Rollback()
	if err != nil {
		t.Fatal(err)
	}
	cards, err := assistant.NewEnvironmentInstalls(t.Context(), i.db, func(ctx context.Context, tx *sql.Tx, member domain.MemberID) (assistant.InstallAccess, error) {
		live, accessErr := i.access(ctx, tx, member)
		live.TrustedTurn, live.Turn, live.Door = true, "retry", protocol.AssistantDoorPhone
		return live, accessErr
	})
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		time.Sleep(time.Until(time.Unix(job.Edit.Expires, 0)))
		if runErr := site.s.RunInstallEditors(ctx); runErr != nil || !site.released || !site.placed {
			t.Fatal("expected a released hold with a recorded placement", runErr)
		}
		site.checkExpiry(t, edit, "", false, 1)
		approve := func(id string) (draft.Result, error) {
			t.Helper()
			op := struct {
				assistant.InstallAuthority
				Draft, ID, Action, Package, Version, Digest, ArgumentDigest string
				Generation, Expires                                         int64
			}{editor.InstallAuthority, edit.Draft, id, "install", job.Package, job.Version, job.Digest,
				job.Edit.ArgumentDigest, edit.Generation, time.Now().Add(10 * time.Minute).Unix()}
			if _, err := i.db.ExecContext(ctx, "INSERT INTO install_cards(id,terms,door,turn_id,created_ns) VALUES(?,?,?,?,?)",
				id, mustJSON(t, op), protocol.AssistantDoorPhone, "retry", time.Now().UnixNano()); err != nil {
				t.Fatal(err)
			}
			return cards.Decide(ctx, editor.Member, id, true)
		}
		next := edit
		next.Operation = "install-retry"
		out, err := approve(next.Operation)
		if !errors.Is(err, assistant.ErrInstallDenied) {
			t.Fatalf("expected refusal for the released session, got %+v, error %v", out, err)
		}
		if pending, listErr := i.installs.Pending(ctx); listErr != nil || len(pending) != 0 {
			t.Fatalf("unexpected pending edits after refusal: %+v, error %v", pending, listErr)
		}
		site.checkExpiry(t, next, "", false, 1)

		editor.PermissionRevision++
		editor.Session = "terminal-" + strings.Repeat("b", 32)
		if err = site.s.GrantInstallEditor(ctx, editor); err != nil {
			t.Fatal(err)
		}
		next.Operation, next.Generation = "install-fresh", edit.Generation+1
		out, err = approve(next.Operation)
		if err != nil || out.Status != "editing" || out.Generation != next.Generation {
			t.Fatalf("expected an edit under the new grant, got %+v, error %v", out, err)
		}
		site.checkExpiry(t, next, editor.Session, true, 1)
	})
}

func TestEditorExpiry(t *testing.T) {
	t.Run("unplaced", func(t *testing.T) { testEditorExpiry(t, false) })
	t.Run("held", func(t *testing.T) { testEditorExpiry(t, true) })
}

func testEditorExpiry(t *testing.T, held bool) {
	w, e := makeEditor(t, true)
	if held {
		w.holdBeforeExpiry(t, e)
	}
	i := w.s.installs
	if _, err := i.db.ExecContext(t.Context(), `CREATE TRIGGER fail_recent BEFORE INSERT ON install_recent
 BEGIN SELECT RAISE(ABORT, 'recent write failed'); END`); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		time.Sleep(time.Until(time.Unix(w.job.Edit.Expires, 0)))
		checkCard := func(state string) {
			t.Helper()
			cards, err := i.installs.Cards(ctx, domain.MemberID(e.Member))
			if err != nil || len(cards) != 1 || cards[0].ID != e.Operation || cards[0].State != state || cards[0].EnvironmentResult != nil {
				t.Fatalf("want one %s card without a result, got %v, error %v", state, cards, err)
			}
		}
		releases := 0
		if held {
			if err := w.s.RunInstallEditors(ctx); !errors.Is(err, context.DeadlineExceeded) || w.released {
				t.Fatal("expected unavailable holder", err)
			}
			w.checkExpiry(t, e, w.job.Edit.Session, true, 1)
			checkCard(protocol.AssistantCardRunning)
			w.canRelease, w.lose = true, true
			if err := w.s.RunInstallEditors(ctx); !errors.Is(err, io.ErrUnexpectedEOF) || !w.released {
				t.Fatal("expected lost release reply", err)
			}
			w.checkExpiry(t, e, w.job.Edit.Session, true, 2)
			checkCard(protocol.AssistantCardRunning)
			releases = 3
		}
		if err := w.s.RunInstallEditors(ctx); err == nil || !strings.Contains(err.Error(), "recent write failed") {
			t.Fatal("expected expiry rollback", err)
		}
		w.checkExpiry(t, e, w.job.Edit.Session, true, releases)
		checkCard(protocol.AssistantCardRunning)
		if _, err := i.db.ExecContext(ctx, "DROP TRIGGER fail_recent"); err != nil {
			t.Fatal(err)
		}
		if held {
			releases++
		}
		for range 2 {
			if err := w.s.RunInstallEditors(ctx); err != nil {
				t.Fatal(err)
			}
			w.checkExpiry(t, e, "", false, releases)
			checkCard(protocol.AssistantCardExpired)
			if pending, err := i.installs.Pending(ctx); err != nil || len(pending) != 0 {
				t.Fatal("expired edit still queued", err)
			}
		}
	})
}

func TestEditorExpiryRechecksGrant(t *testing.T) {
	w, e := makeEditor(t, true)
	w.holdBeforeExpiry(t, e)
	w.canRelease = true
	i := w.s.installs
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		time.Sleep(time.Until(time.Unix(w.job.Edit.Expires, 0)))
		var revoked bool
		err := i.installs.ExpireQueued(ctx, e, i.checkQueuedEditor, func(ctx context.Context, job assistant.InstallJob) error {
			if err := w.releaseEditorHold(ctx, job); err != nil {
				return err
			}
			_, err := i.db.ExecContext(ctx, "UPDATE install_grants SET revoked=1")
			revoked = err == nil
			return err
		})
		if err == nil || !revoked {
			t.Fatal("expected the changed grant to block expiry", err)
		}
		w.checkExpiry(t, e, w.job.Edit.Session, true, 1)
	})
}

func TestEditorPlacementRetry(t *testing.T) {
	w, e := makeEditor(t, true)
	w.holdBeforeExpiry(t, e)
	w.placed = false
	if err := w.s.RunInstallEditors(t.Context()); err == nil {
		t.Fatal("expected to wait for the original placement")
	}
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Unix(w.job.Edit.Expires, 0)))
		if err := w.s.RunInstallEditors(t.Context()); err == nil {
			t.Fatal("expected to keep the pending job")
		}
		w.checkExpiry(t, e, w.job.Edit.Session, true, 0)
	})
}

func TestEditorExpiryRequiresProof(t *testing.T) {
	for name, change := range map[string]string{
		"missing":     "DELETE FROM install_queue",
		"unmarked":    "UPDATE install_queue SET placing=0",
		"generation":  "UPDATE install_queue SET generation=generation+1",
		"payload":     "UPDATE install_queue SET payload=X''",
		"receipt":     "UPDATE draft_operations SET result=X''",
		"revoked":     "UPDATE install_grants SET revoked=1",
		"reservation": "INSERT INTO install_reservations SELECT operation,request FROM draft_operations",
		"dispatch":    "INSERT INTO install_editors(operation,route,job,session,generation) SELECT 'other',X'',X'',editor,generation FROM drafts",
		"capture":     "INSERT INTO editor_captures(operation,evidence) SELECT id,X'' FROM install_jobs",
		"lost route":  "DELETE FROM install_editors",
	} {
		t.Run(name, func(t *testing.T) {
			w, e := makeEditor(t, true)
			if name == "lost route" {
				if _, _, err := w.s.ReserveInstall(t.Context(), e); err != nil {
					t.Fatal(err)
				}
				w.holds = 0
			} else {
				w.holdBeforeExpiry(t, e)
			}
			if _, err := w.s.installs.db.ExecContext(t.Context(), change); err != nil {
				t.Fatal(err)
			}
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				time.Sleep(time.Until(time.Unix(w.job.Edit.Expires, 0)))
				if err := w.s.RunInstallEditors(ctx); err == nil {
					t.Fatal("expected the draft to remain busy")
				}
				w.checkExpiry(t, e, w.job.Edit.Session, name != "missing" && name != "lost route", 0)
				if pending, err := w.s.installs.installs.Pending(ctx); err != nil || len(pending) != 1 || pending[0] != e {
					t.Fatal("lost pending edit", err)
				}
			})
		})
	}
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
	if w.holds != 2 || w.runs != 1 || w.removes != 2 || w.releaseCalls != 0 {
		t.Fatalf("holds %d runs %d removals %d releases %d", w.holds, w.runs, w.removes, w.releaseCalls)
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
