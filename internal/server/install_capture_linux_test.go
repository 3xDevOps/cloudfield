package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

func testInstallEditor(t *testing.T, db *store.DB, images InstallImages) (*InstallController, InstallEditorGrant, draftterminal.Edit) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	member := &domain.Member{DisplayName: "editor", TailnetLogin: "editor@", Role: domain.RoleCollaborator}
	must(db.CreateMember(ctx, member))
	must(db.BindIdentity(ctx, &domain.Identity{Member: member.ID, Provider: "github", Subject: "10"}))
	must(db.StartMembershipHistory(ctx))
	_, changes, err := db.MembershipHistory(ctx, nil)
	must(err)
	if len(changes) != 1 || changes[0].After == nil {
		t.Fatal("missing membership")
	}
	binding := changes[0]
	owner := draft.Owner{Cluster: "cluster", Team: workersTeam, Member: string(member.ID)}
	identity := InstallIdentity{Cluster: owner.Cluster, Team: owner.Team, Member: member.ID, Subject: binding.Subject, Binding: *binding.After, WriterGeneration: 2}
	editor := InstallEditorGrant{InstallAuthority: assistant.InstallAuthority{Cluster: owner.Cluster, Team: owner.Team, Member: member.ID,
		Session: "editor", ControllerRevision: identity.WriterGeneration, MembershipRevision: binding.Sequence, PermissionRevision: 3}, Expires: time.Now().Add(2 * time.Hour).Unix()}
	control, err := NewInstallController(owner.Cluster, owner.Team, &InstallGrants{
		Images:      images,
		Observe:     func(context.Context, domain.MemberID) (InstallIdentity, error) { return identity, nil },
		FenceEditor: func(context.Context, *sql.Tx, assistant.InstallJob) error { return errInstallScope },
		Released: func(context.Context, *sql.Tx, draft.Request, draft.Request) (assistant.InterruptGrant, error) {
			return assistant.InterruptGrant{}, errInstallScope
		},
		Current: func(context.Context, *sql.Tx, draft.Request, draftterminal.Transfer) (int64, workerrecovery.Target, error) {
			return 0, workerrecovery.Target{}, errInstallScope
		},
	})
	must(err)
	return control, editor, draftterminal.Edit{Owner: owner, Draft: "draft", Generation: 1, Operation: "install-example"}
}

func approveTestInstall(t *testing.T, s *Server, editor InstallEditorGrant, edit draftterminal.Edit) assistant.InstallJob {
	t.Helper()
	ctx := t.Context()
	sum := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	pkg := sum("package")
	args := sum(fmt.Sprintf(`{"package":"example","version":"1","digest":%q}`, pkg))
	op := struct {
		assistant.InstallAuthority
		Draft, ID, Action, Package, Version, Digest, ArgumentDigest string
		Generation, Expires                                         int64
	}{editor.InstallAuthority, edit.Draft, edit.Operation, "install", "example", "1", pkg, args, 0, time.Now().Add(10 * time.Minute).Unix()}
	turn := assistant.InstallAccess{InstallAuthority: editor.InstallAuthority, Granted: true, TrustedTurn: true, Turn: "turn", Door: assistant.Door("").Door}
	cards, err := assistant.NewEnvironmentInstalls(ctx, s.installs.db, func(context.Context, *sql.Tx, domain.MemberID) (assistant.InstallAccess, error) { return turn, nil })
	if err != nil {
		t.Fatal(err)
	}
	raw := mustJSON(t, op)
	if _, err = s.installs.db.ExecContext(ctx, "INSERT INTO install_cards(id,terms,door,turn_id,created_ns) VALUES(?,?,?,?,?)", edit.Operation, raw, turn.Door, turn.Turn, time.Now().UnixNano()); err != nil {
		t.Fatal(err)
	}
	if out, decideErr := cards.Decide(ctx, editor.Member, edit.Operation, true); decideErr != nil || out.Status != "editing" {
		t.Fatal(out, decideErr)
	}
	tx, err := s.installs.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	job, err := s.installs.installs.Pickup(ctx, tx, edit)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func newApprovedEditor(t *testing.T) (*Server, draftterminal.Edit, assistant.InstallJob) {
	t.Helper()
	ctx, dir := t.Context(), t.TempDir()
	db, err := storetest.OpenDurable(filepath.Join(dir, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	control, editor, edit := testInstallEditor(t, db, stagedPublication{})
	objects, err := artifact.Open(filepath.Join(dir, "objects"), edit.Team, [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{db: db}
	cfg := Config{DurableCommits: true, AssistantSandbox: true, Workers: &WorkerSessions{Team: edit.Team,
		Environment: func(context.Context, string, string) (string, error) { return "", errInstallScope }}}
	s.installs, err = control.prepare(ctx, s, &cfg, objects)
	if err != nil {
		t.Fatal(err)
	}
	s.assistant = assistant.New(assistant.Config{Sandbox: true, Store: db, Installs: s.installs.installs})
	t.Cleanup(s.assistant.BeginClose)
	if err = s.GrantInstallEditor(ctx, editor); err != nil {
		t.Fatal(err)
	}
	return s, edit, approveTestInstall(t, s, editor, edit)
}

func TestInstallCapture(t *testing.T) {
	for _, name := range []string{"clean", "partial"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s, edit, job := newApprovedEditor(t)
			i := s.installs
			source := workerrecovery.Session{Team: edit.Team, Run: domain.RunID(job.Edit.Session), Worker: "first", Generation: 7}
			target := workerrecovery.Target{Source: source, Worker: "next", Generation: 8}
			i.grants.FenceEditor = func(context.Context, *sql.Tx, assistant.InstallJob) error { return nil }
			i.grants.Current = func(_ context.Context, _ *sql.Tx, _ draft.Request, x draftterminal.Transfer) (int64, workerrecovery.Target, error) {
				if x.Target.Worker != "" {
					return 1, target, nil
				}
				return 1, workerrecovery.Target{Source: source}, nil
			}
			point := artifact.Point{Capture: artifact.Capture{Run: source.Run, Generation: source.Generation, Wake: 1, At: time.Now().UTC(), Clean: name == "clean"},
				Size: int64(len(name)), Disk: sha256.Sum256([]byte(name))}
			if _, err := i.retainInstall(ctx, edit, source, point, strings.NewReader(name)); err == nil {
				t.Fatal("retained before reservation")
			}
			if got, _, err := s.ReserveInstall(ctx, edit); err != nil || got != job {
				t.Fatal("reserve", err)
			}
			saved, err := i.retainInstall(ctx, edit, source, point, strings.NewReader(name))
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.RetainedInstall(ctx, edit)
			if point.Clean && (err != nil || got != saved) || !point.Clean && (err == nil || got != (draftterminal.Transfer{})) {
				t.Fatal("unexpected collector input", err)
			}
			stop := job.Edit
			stop.Action, stop.Operation, stop.Expected = "interrupt", "stop", edit.Generation
			i.grants.Released = func(context.Context, *sql.Tx, draft.Request, draft.Request) (assistant.InterruptGrant, error) {
				return assistant.InterruptGrant{Request: stop, EditorReleased: true, WriterGeneration: stop.ControllerRevision}, nil
			}
			if out, stopErr := s.InterruptInstall(ctx, edit, stop); stopErr != nil || out.Failure != "interrupted" {
				t.Fatal("interrupt", stopErr)
			}
			if _, err = s.RetainedInstall(ctx, edit); err == nil {
				t.Fatal("interrupted capture offered for publication")
			}
			calls := 0
			install := func(_ context.Context, dst workerrecovery.Target, restored workerrecovery.Restore) error {
				calls++
				raw, readErr := io.ReadAll(restored.State)
				if readErr != nil || string(raw) != name || dst != target || restored.Point != saved.Point {
					t.Fatal("restored a different draft", readErr)
				}
				return nil
			}
			scratch := t.TempDir()
			wrong := target
			wrong.Source.Worker = "other"
			if i.stageInstall(ctx, edit, wrong, scratch, install) == nil {
				t.Fatal("accepted another source")
			}
			if err = i.stageInstall(ctx, edit, target, scratch, install); err != nil {
				t.Fatal(err)
			}
			if i.stageInstall(ctx, edit, target, scratch, install) == nil || calls != 1 {
				t.Fatal("expected a single restore")
			}
		})
	}
}
