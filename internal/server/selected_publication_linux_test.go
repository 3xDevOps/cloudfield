package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestSelectedPublication(t *testing.T) {
	t.Run("launch", func(t *testing.T) { testSelectedPublication(t, "launch") })
	t.Run("edit", func(t *testing.T) { testSelectedPublication(t, "edit") })
}

func testSelectedPublication(t *testing.T, revoke string) {
	ctx, dir := t.Context(), t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sum := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	const raw, program = "raw environment", "program"
	dbPath := filepath.Join(dir, "server.db")
	db, err := storetest.OpenDurable(dbPath)
	must(err)
	defer func() { _ = db.Close() }()
	member := &domain.Member{DisplayName: "editor", TailnetLogin: "editor@", Role: domain.RoleCollaborator}
	must(db.CreateMember(ctx, member))
	must(db.BindIdentity(ctx, &domain.Identity{Member: member.ID, Provider: "github", Subject: "10"}))
	ws := &domain.Workspace{Name: "project"}
	must(db.CreateWorkspace(ctx, ws))
	must(db.GrantWorkspace(ctx, ws.ID, member.ID, ""))
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "test", Harness: "fake", Branch: "work", Mode: domain.LaunchTUI, Status: domain.RunQueued}
	must(db.CreateRun(ctx, run))
	must(db.StartMembershipHistory(ctx))
	_, changes, err := db.MembershipHistory(ctx, nil)
	must(err)
	if len(changes) != 1 || changes[0].After == nil {
		t.Fatal("missing membership")
	}
	binding := changes[0]
	owner := draft.Owner{Cluster: "cluster", Team: workersTeam, Member: string(member.ID)}
	identity := InstallIdentity{Cluster: owner.Cluster, Team: owner.Team, Member: member.ID, Subject: binding.Subject, Binding: *binding.After, WriterGeneration: 2}
	expires := time.Now().Add(time.Hour)
	editor := InstallEditorGrant{InstallAuthority: assistant.InstallAuthority{Cluster: owner.Cluster, Team: owner.Team, Member: member.ID,
		Session: "editor", ControllerRevision: identity.WriterGeneration, MembershipRevision: binding.Sequence, PermissionRevision: 3}, Expires: expires.Add(time.Hour).Unix()}
	pin := draft.Request{Owner: owner, Version: 1, ControllerRevision: editor.ControllerRevision, MembershipRevision: binding.Sequence, AuthorizationRevision: 4,
		Session: string(run.ID), Draft: "draft", Operation: "launch", Action: "pin", Scope: "launch", Expected: 1, ArgumentDigest: sum("launch"), Expires: expires.Unix()}
	edit := draftterminal.Edit{Owner: owner, Draft: pin.Draft, Generation: 1, Operation: "install-example"}
	launch := InstallLaunchGrant{Launch: draftterminal.Launch{Edit: edit, Pin: pin, Dir: filepath.Join(dir, "pin")}, EditorRevision: editor.PermissionRevision,
		Image: "cloudfield/member-one:1", ImageDigest: sum(raw)}
	snapshot, err := draft.NewSnapshot(draft.Seal{Owner: owner, Version: 1, Draft: pin.Draft, Generation: 1, Digest: launch.ImageDigest,
		Complete: true, Verified: true, RootMount: 1, Files: []draft.SealedFile{{Path: "item", Device: 1, Inode: 1, Links: 1, Mount: 1, Size: 1, Ranges: []draft.FileRange{{Kind: "data", End: 1}}}}})
	must(err)
	disk := vmimage.ProgramVersion{Version: 1, Team: owner.Team, Member: owner.Member, Generation: 1, Size: int64(len(program)), Digest: sum(program)}
	source := &stagedPublication{pin: pin, pub: draft.Publication{Session: pin.Session, Snapshot: snapshot, Disk: disk},
		path: filepath.Join(dir, "program"), imagePath: filepath.Join(dir, "image")}
	must(os.WriteFile(source.path, []byte(program), 0400))
	must(os.WriteFile(source.imagePath, []byte(raw), 0400))
	control, err := NewInstallController(owner.Cluster, owner.Team, &InstallGrants{
		Images:      source,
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
	objects, err := artifact.Open(filepath.Join(dir, "objects"), owner.Team, [32]byte{1})
	must(err)
	site := newWorkerSite(t)
	spec, err := workerplacement.SpecSum(&hostpb.HostSpec{Image: launch.Image, ImageDigest: launch.ImageDigest, CpuLimit: 1, MemoryLimitBytes: 1 << 30})
	must(err)
	chosen := workerplacement.Reservation{Operator: workersOperator, Worker: "w1", Seq: 5, OrderRef: workersRef, Spec: spec,
		Held: true, HoldID: sum("hold"), Admit: 1, Create: workerplacement.Call{ID: "create0000000001", Seq: 2}, Boot: workerplacement.Call{ID: "boot000000000001", Seq: 3},
		Request: workerplacement.Request{Version: placementv1.Version, Cell: workersCell, Team: owner.Team, Controller: site.placing.Controller, Epoch: site.cfg.Epoch,
			Session: pin.Session, Generation: 7, Kind: "session", Class: "standard", CreateID: "selected00000001", EndBy: signed.At(expires.Add(2 * time.Hour)),
			Shape: placementv1.Shape{CPUMillis: 1000, MemoryBytes: 1 << 30}}}
	live := chosen
	var revision int64
	save := func() {
		t.Helper()
		revision++
		live.Revision = revision
		must(site.records.Save(live))
	}
	save()
	start := func() (*Server, *WorkerSessions) {
		t.Helper()
		s := &Server{db: db, assistant: assistant.New(assistant.Config{Sandbox: true, Store: db})}
		cfg := Config{DurableCommits: true, AssistantSandbox: true, Workers: &WorkerSessions{Operator: workersOperator, Cell: workersCell, Team: owner.Team, Epoch: site.cfg.Epoch,
			SignIns: revoke == "launch", HoldPath: "/test/hold", FinalizePath: "/test/finalize",
			Environment: func(ctx context.Context, run, image string) (string, error) {
				r, selected, pinErr := s.InstallPin(ctx, run, image)
				if pinErr == nil && r != pin {
					t.Fatal("resolved a different publication")
				}
				return selected.Digest, pinErr
			}}}
		installs, prepareErr := control.prepare(ctx, s, &cfg, objects)
		must(prepareErr)
		s.installs = installs
		if cfg.Workers.LaunchEnvironment == nil || cfg.Workers.CheckEnvironment == nil {
			t.Fatal("missing selected worker resolver")
		}
		active := &workerSessions{workers: &workers[*sshd.HostConn]{placer: site.placer}}
		s.workers = active
		if cfg.Workers.SignIns {
			s.workers = newSignInWorkers(active, owner.Team, dir)
		}
		return s, cfg.Workers
	}
	s, workers := start()
	must(s.GrantInstallEditor(ctx, editor))
	must(s.GrantInstallLaunch(ctx, launch))

	// The Assistant turn ends before the session selects its environment.
	pkg := sum("package")
	args := sum(fmt.Sprintf(`{"package":"example","version":"1","digest":%q}`, pkg))
	op := struct {
		assistant.InstallAuthority
		Draft, ID, Action, Package, Version, Digest, ArgumentDigest string
		Generation, Expires                                         int64
	}{editor.InstallAuthority, edit.Draft, edit.Operation, "install", "example", "1", pkg, args, 0, editor.Expires}
	turn := assistant.InstallAccess{InstallAuthority: editor.InstallAuthority, Granted: true, TrustedTurn: true, Turn: "turn", Door: assistant.Door("").Door}
	cards, err := assistant.NewEnvironmentInstalls(ctx, s.installs.db, func(context.Context, *sql.Tx, domain.MemberID) (assistant.InstallAccess, error) { return turn, nil })
	must(err)
	exec := func(query string, args ...any) {
		t.Helper()
		_, execErr := s.installs.db.ExecContext(ctx, query, args...)
		must(execErr)
	}
	exec("INSERT INTO install_cards(id,terms,door,turn_id,created_ns) VALUES(?,?,?,?,?)", edit.Operation, mustJSON(t, op), turn.Door, turn.Turn, time.Now().UnixNano())
	_, err = cards.Decide(ctx, member.ID, edit.Operation, true)
	must(err)
	outcome := mustJSON(t, map[string]any{"Schema": 1, "Operation": op, "Generation": 1, "Status": "published", "Digest": launch.ImageDigest, "UncompressedBytes": snapshot.Total})
	exec("UPDATE install_jobs SET result=? WHERE id=?", outcome, edit.Operation)
	exec("UPDATE drafts SET editor='',published=generation,total=?,digest=?", snapshot.Total, launch.ImageDigest)

	deny := func(reason, image, digest string) {
		t.Helper()
		got, launchErr := workers.LaunchEnvironment(ctx, chosen, image, digest)
		if launchErr == nil || got.Image != nil || got.Program != nil {
			t.Fatalf("%s returned an environment: %v", reason, launchErr)
		}
	}
	deny("no committed pin", launch.Image, launch.ImageDigest)
	var pins int
	must(s.installs.db.QueryRowContext(ctx, "SELECT count(*) FROM draft_operations WHERE operation=?", pin.Operation).Scan(&pins))
	if pins != 0 {
		t.Fatal("selected worker created a pin")
	}
	imagePath := source.imagePath
	source.imagePath = ""
	digest, err := workers.Environment(ctx, pin.Session, launch.Image)
	must(err)
	if digest != launch.ImageDigest {
		t.Fatal("wrong raw environment digest", digest)
	}
	exec("UPDATE drafts SET generation=2,published=2,digest=?", sum("later"))
	must(os.Remove(source.path))
	s.assistant.BeginClose()
	must(db.Close())
	reopened, err := storetest.OpenDurable(dbPath)
	must(err)
	db = reopened
	s, workers = start()
	defer s.assistant.BeginClose()
	deny("missing raw image", launch.Image, digest)
	source.imagePath = filepath.Join(dir, "another")
	must(os.WriteFile(source.imagePath, []byte("other raw image"), 0400))
	deny("other raw bytes", launch.Image, digest)
	source.imagePath = imagePath
	if workers.CheckEnvironment(ctx, chosen) == nil {
		t.Fatal("authorized an unbound destination")
	}
	if _, _, err = s.InstallPin(ctx, pin.Session, "other"); err == nil {
		t.Fatal("resolved a different image")
	}
	deny("different image", "other", digest)
	deny("program digest as image digest", launch.Image, disk.Digest)
	got, err := workers.LaunchEnvironment(ctx, chosen, launch.Image, digest)
	must(err)
	if got.Image == nil || got.Program == nil || got.Check == nil {
		t.Fatal("missing streams or reservation check")
	}
	defer func() { _ = got.Image.Close() }()
	defer func() { _ = got.Program.Close() }()
	if got.Member != owner.Member || got.Generation != disk.Generation || got.ImageDigest != digest || got.ProgramDigest != disk.Digest ||
		got.ImageSize != int64(len(raw)) || got.ProgramSize != disk.Size {
		t.Fatal("wrong environment selection")
	}
	must(got.Check(ctx))
	for want, stream := range map[string]io.Reader{raw: got.Image, program: got.Program} {
		data, readErr := io.ReadAll(stream)
		must(readErr)
		if string(data) != want {
			t.Fatalf("read %q, want %q", data, want)
		}
	}
	must(workers.CheckEnvironment(ctx, chosen))
	live.Worker = "w2"
	save()
	if got.Check(ctx) == nil {
		t.Fatal("kept staging after the reservation moved")
	}
	deny("stale reservation", launch.Image, digest)
	if workers.CheckEnvironment(ctx, live) == nil {
		t.Fatal("reused selection on another worker")
	}
	live = chosen
	save()
	must(got.Check(ctx))
	live.Request.IssuedAt = signed.At(time.Now().Add(-time.Hour))
	live.Request.CreateBy = signed.At(time.Now().Add(-time.Minute))
	save()
	if workers.CheckEnvironment(ctx, live) == nil {
		t.Fatal("allowed expired create")
	}
	live.Create.State = hostcall.StatusDone
	live.Closed = true
	save()
	must(workers.CheckEnvironment(ctx, live))
	if got.Check(ctx) == nil {
		t.Fatal("reopened staging after create")
	}
	live = chosen
	save()
	exec("UPDATE draft_programs SET digest=?", sum("other"))
	if workers.CheckEnvironment(ctx, live) == nil {
		t.Fatal("dispatched another version")
	}
	exec("UPDATE draft_programs SET digest=?", disk.Digest)
	must(workers.CheckEnvironment(ctx, live))
	if revoke == "edit" {
		synctest.Test(t, func(t *testing.T) {
			observe := s.installs.grants.Observe
			defer func() { s.installs.grants.Observe = observe }()
			calls := 0
			s.installs.grants.Observe = func(ctx context.Context, member domain.MemberID) (InstallIdentity, error) {
				calls++
				if calls == 2 {
					time.Sleep(time.Until(time.Unix(pin.Expires, 0)))
				}
				return observe(ctx, member)
			}
			if workers.CheckEnvironment(t.Context(), chosen) == nil || calls != 2 {
				t.Fatal("expected launch expiry during the last observation", calls)
			}
		})
	}
	if revoke == "launch" {
		must(s.RevokeInstallGrant(ctx, revoke, pin.Session, pin.AuthorizationRevision))
	} else {
		must(s.RevokeInstallGrant(ctx, revoke, owner.Member, editor.PermissionRevision))
	}
	if got.Check(ctx) == nil || workers.CheckEnvironment(ctx, chosen) == nil {
		t.Fatal("kept staging after grant revocation")
	}
	deny("revoked grant", launch.Image, digest)
}
